package koordinator

import (
	"context" // Context
	"errors"  // New
    "sync"
	"time"
	"vektordeposu/vektor" // Sonuc
	"vektordeposu/kumepb"
)

// Yerlesim, kayıtların hangi düğümlerde saklanacağına karar veren ve kayıtları
// o düğümlerden geri toplayan katmandır. İstemci sunucusu (sunucu.go) yalnızca
// bu arayüzü kullanmaktadır; kume.conf'taki YERLESIM değeriyle seçilmektedir:
//
//	YERLESIM=basit   BasitYerlesim (basit_yerlesim.go): hazır, geçici
//	YERLESIM=shard   ShardYerlesim (aşağıda): ★ sizin yazacağınız
type Yerlesim interface {
	// Ekle, kaydı R düğüme yazmaktadır. nil döndüyse kayıt R düğümde fsync ile
	// yazılmış ve katalog da diske fsync ile yazılmıştır ("OK bir sözdür").
	// Hatalar: ErrVar, ErrYetersizKopya.
	Ekle(ctx context.Context, id uint64, metin string, v []byte) error

	// Getir, kaydın metnini kopyaların bulunduğu düğümlerden okumaktadır.
	// Hatalar: ErrBulunamadi (katalogda yok), ErrErisilemez (bütün kopyalar ölü).
	Getir(ctx context.Context, id uint64) (string, error)

	// Sor, soru vektörüne en yakın k kaydı bulmaktadır. cevapVeren/sorgulanan,
	// istemciye "RESULTS n 4/5" biçiminde bildirilmektedir.
	Sor(ctx context.Context, v []byte, k int) (sonuclar []vektor.Sonuc, cevapVeren, sorgulanan int, err error)

	// Toplam, katalogdaki kayıt sayısıdır (STATS çıktısının TOPLAM satırı).
	Toplam() int
}

var (
	ErrVar           = errors.New("VAR")
	ErrYetersizKopya = errors.New("YETERSIZ_KOPYA")
	ErrBulunamadi    = errors.New("NOT_FOUND")
	ErrErisilemez    = errors.New("ERISILEMEZ")
	ErrYapilmadi     = errors.New("henüz yazılmadı")
)

const shardSayisi = 64

// ShardYerlesim, vektörleri ID numaralarına göre parçalara ayırır.
// Belirlenen kopya sayısı kadar depolama düğümüne dağıtır.
type ShardYerlesim struct {
	kume    *Kume
	kopya   int      // R
	veri    string   // katalog.log'un klasörü
	katalog *Katalog // Üye 4'ün katalog.go içinde yazacağı yapı

	mu        sync.Mutex
	beklemede map[uint64]bool // eşzamanlı aynı id Ekle koruması
}

// YeniShardYerlesim, verilen düğüm havuzu ve kopya sayısıyla yeni bir parçalı yerleşim yöneticisi oluşturur.
func YeniShardYerlesim(kume *Kume, kopya int, veri string) (*ShardYerlesim, error) {
	if kopya <= 0 {
		kopya = 1
	}
	katalog, err := YeniKatalog(veri)
	if err != nil {
		return nil, err
	}
	return &ShardYerlesim{
		kume:      kume,
		kopya:     kopya,
		veri:      veri,
		katalog:   katalog,
		beklemede: make(map[uint64]bool),
	}, nil
}

// adayDugumler, bir id'nin shard'ına göre canlı düğümleri sıralı döndürür.
func (y *ShardYerlesim) adayDugumler(id uint64) []Uye {
	canli := y.kume.CanliUyeler()
	if len(canli) == 0 {
		return nil
	}
	shard := int(id % shardSayisi)
	sirali := make([]Uye, 0, len(canli))
	for i := 0; i < len(canli); i++ {
		sirali = append(sirali, canli[(shard+i)%len(canli)])
	}
	return sirali
}
// Ekle, vektörü ilgili parçanın sorumlu olduğu canlı düğümlere kopya sayısı kadar paralel olarak yazar.
func (y *ShardYerlesim) Ekle(ctx context.Context, id uint64, metin string, v []byte) error {
	// Eşzamanlı aynı id ve mevcut kayıt kontrolü
	y.mu.Lock()
	if y.katalog.VarMi(id) || y.beklemede[id] {
		y.mu.Unlock()
		return ErrVar
	}
	y.beklemede[id] = true
	y.mu.Unlock()

	defer func() {
		y.mu.Lock()
		delete(y.beklemede, id)
		y.mu.Unlock()
	}()

	adaylar := y.adayDugumler(id)
	if len(adaylar) < y.kopya {
		return ErrYetersizKopya
	}

	var basarili []uint32
	denenen := make(map[uint32]bool)

	// Önce R düğüme PARALEL gönder (3 sn timeout), başarısız olursa yedek canlı düğüm dene
	for len(basarili) < y.kopya {
		eksik := y.kopya - len(basarili)
		var grup []Uye
		for _, u := range adaylar {
			if !denenen[u.ID] {
				grup = append(grup, u)
				denenen[u.ID] = true
				if len(grup) == eksik {
					break
				}
			}
		}
		if len(grup) == 0 {
			break
		}

		sonucCh := make(chan uint32, len(grup))
		var wg sync.WaitGroup
		for _, u := range grup {
			wg.Add(1)
			go func(dugumID uint32) {
				defer wg.Done()
				c, err := y.kume.Istemci(dugumID)
				if err != nil {
					return
				}
				rpcCtx, iptal := context.WithTimeout(ctx, 3*time.Second)
				defer iptal()
				_, err = c.Kaydet(rpcCtx, &kumepb.KaydetIstek{
					Id:     id,
					Metin:  metin,
					Vektor: v,
				})
				if err == nil {
					sonucCh <- dugumID
				}
			}(u.ID)
		}
		wg.Wait()
		close(sonucCh)

		for dID := range sonucCh {
			basarili = append(basarili, dID)
		}
	}

	if len(basarili) < y.kopya {
		return ErrYetersizKopya
	}

	// Kalıcı kataloga yazma ve fsync işi Üye 4'ün Katalog.Ekle metodunda
	return y.katalog.Ekle(id, basarili)
}
// Getir, verilen ID'ye sahip kaydı sorumlu canlı düğümlerden arayarak döner.
func (y *ShardYerlesim) Getir(ctx context.Context, id uint64) (string, error) {
	dugumler, varMi := y.katalog.Getir(id)
	if !varMi || len(dugumler) == 0 {
		return "", ErrBulunamadi
	}

	// Canlı düğümleri öne al
	var canlilar, oluler []uint32
	for _, dID := range dugumler {
		if u, ok := y.kume.Uye(dID); ok && u.Canli {
			canlilar = append(canlilar, dID)
		} else {
			oluler = append(oluler, dID)
		}
	}
	sirali := append(canlilar, oluler...)

	for _, dID := range sirali {
		c, err := y.kume.Istemci(dID)
		if err != nil {
			continue
		}
		rpcCtx, iptal := context.WithTimeout(ctx, 1*time.Second)
		cevap, err := c.Getir(rpcCtx, &kumepb.GetirIstek{Id: id})
		iptal()
		if err == nil && cevap != nil {
			return cevap.Metin, nil
		}
	}

	return "", ErrErisilemez
}
// Sor, sorguyu tüm canlı düğümlere paralel gönderir, aynı ID'li kopya sonuçları tekilleştirir
// En yakın k sonucu döner.
func (y *ShardYerlesim) Sor(ctx context.Context, v []byte, k int) ([]vektor.Sonuc, int, int, error) {
	canli := y.kume.CanliUyeler()
	sorgulanan := len(canli)
	if sorgulanan == 0 {
		return nil, 0, 0, nil
	}

	type araCevap struct {
		basarili bool
		sonuclar []vektor.Sonuc
	}
	ch := make(chan araCevap, sorgulanan)
	var wg sync.WaitGroup

	for _, u := range canli {
		wg.Add(1)
		go func(dugumID uint32) {
			defer wg.Done()
			c, err := y.kume.Istemci(dugumID)
			if err != nil {
				ch <- araCevap{basarili: false}
				return
			}
			rpcCtx, iptal := context.WithTimeout(ctx, 2*time.Second)
			defer iptal()
			cevap, err := c.Ara(rpcCtx, &kumepb.AraIstek{Vektor: v, K: uint32(k)})
			if err != nil || cevap == nil {
				ch <- araCevap{basarili: false}
				return
			}
			var liste []vektor.Sonuc
			for _, s := range cevap.Sonuclar {
				liste = append(liste, vektor.Sonuc{
					ID:    s.Id,
					Skor:  s.Skor,
					Metin: s.Metin,
				})
			}
			ch <- araCevap{basarili: true, sonuclar: liste}
		}(u.ID)
	}
	wg.Wait()
	close(ch)

	cevapVeren := 0
	gorulen := make(map[uint64]bool)
	var tumSonuclar []vektor.Sonuc

	for cvp := range ch {
		if !cvp.basarili {
			continue
		}
		cevapVeren++
		for _, s := range cvp.sonuclar {
			if gorulen[s.ID] || !y.katalog.VarMi(s.ID) {
				continue
			}
			gorulen[s.ID] = true
			tumSonuclar = append(tumSonuclar, s)
		}
	}

	return vektor.EnIyiK(tumSonuclar, k), cevapVeren, sorgulanan, nil
}
// Toplam, kümedeki düğümlerde tutulan tekil vektör sayısını hesaplar.
func (y *ShardYerlesim) Toplam() int {
	return y.katalog.Toplam()
}