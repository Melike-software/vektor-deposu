package koordinator

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"vektordeposu/kumepb"
	"vektordeposu/vektor"
)

// Yerlesim, kayıtların hangi düğümlerde saklanacağına karar veren ve kayıtları
// o düğümlerden geri toplayan katmandır. İstemci sunucusu (sunucu.go) yalnızca
// bu arayüzü kullanmaktadır; kume.conf'taki YERLESIM değeriyle seçilmektedir:
//
//	YERLESIM=basit   BasitYerlesim (basit_yerlesim.go): hazır, geçici
//	YERLESIM=shard   ShardYerlesim (aşağıda)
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
	ErrYapilmadi     = errors.New("henüz yazılmadı") // sunucu.go kullanıyor, silinmemeli
)

const (
	shardSayisi = 64

	kaydetZamanAsimi = 3 * time.Second
	getirZamanAsimi  = 1 * time.Second
	araZamanAsimi    = 2 * time.Second

	haritaDosyasi = "shard_haritasi.log"
)

// idShard, id'yi bir shard'a eşler. Doğrudan id%64 yerine splitmix64 karıştırması
// kullanılır; böylece id'ler düzenli artmasa da (ör. hep çift, hep 100'ün katı)
// shard'lara eşit dağılır.
func idShard(id uint64) int {
	z := id + 0x9e3779b97f4a7c15
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	z ^= z >> 31
	return int(z % shardSayisi)
}

// ---------------------------------------------------------------------------
// Shard haritası
// ---------------------------------------------------------------------------

// shardHaritasi, her shard'ın hangi R düğüme ait olduğunu tutar ve
// shard_haritasi.log dosyasına yalnızca sona ekleyerek kalıcı yazar.
//
// Satır biçimi:  <shard> <düğüm1>,<düğüm2>,...\n
// Aynı shard için birden fazla satır varsa sonuncusu geçerlidir.
//
// Bir shard'a ilk kayıt geldiğinde, o anda en az shard'a sahip R canlı düğüm
// atanır. 64 shard × R slot düğümlere neredeyse eşit dağılır (5 düğüm, R=2 için
// her düğüme 25-26 shard); id'ler de shard'lara eşit dağıldığı için düğüm başına
// kayıt sayısı ortalamaya yakın kalır.
//
// Harita yalnızca "yeni kayıt nereye yazılsın" sorusunu cevaplar. Bir kaydın
// gerçekte hangi düğümlerde olduğu katalogda tutulur; bu yüzden haritanın
// sonradan değişmesi eski kayıtları etkilemez.
type shardHaritasi struct {
	mu    sync.Mutex
	dosya *os.File
	kopya int
	atama [shardSayisi][]uint32
}

func yukleHarita(klasor string, kopya int) (*shardHaritasi, error) {
	if err := os.MkdirAll(klasor, 0o755); err != nil {
		return nil, err
	}
	yol := filepath.Join(klasor, haritaDosyasi)

	icerik, err := os.ReadFile(yol)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}

	h := &shardHaritasi{kopya: kopya}

	// Sonu '\n' ile bitmeyen satır, yazılırken kill -9 ile yarım kalmıştır: atılır.
	tam := bytes.LastIndexByte(icerik, '\n') + 1
	for _, satir := range strings.Split(string(icerik[:tam]), "\n") {
		if satir == "" {
			continue
		}
		shard, dugumler, err := haritaSatiriCoz(satir)
		if err != nil {
			log.Printf("shard: harita satırı atlandı (%q): %v", satir, err)
			continue
		}
		h.atama[shard] = dugumler
	}

	dosya, err := os.OpenFile(yol, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	// Yarım satırı kes ki sonraki eklemeler temiz bir satır başından başlasın.
	if tam != len(icerik) {
		if err := dosya.Truncate(int64(tam)); err != nil {
			dosya.Close()
			return nil, err
		}
	}
	if _, err := dosya.Seek(int64(tam), 0); err != nil {
		dosya.Close()
		return nil, err
	}
	h.dosya = dosya
	return h, nil
}

func haritaSatiriCoz(satir string) (int, []uint32, error) {
	alanlar := strings.Fields(satir)
	if len(alanlar) != 2 {
		return 0, nil, errors.New("alan sayısı hatalı")
	}
	shard, err := strconv.Atoi(alanlar[0])
	if err != nil || shard < 0 || shard >= shardSayisi {
		return 0, nil, errors.New("geçersiz shard")
	}
	var dugumler []uint32
	for _, s := range strings.Split(alanlar[1], ",") {
		n, err := strconv.ParseUint(s, 10, 32)
		if err != nil {
			return 0, nil, err
		}
		dugumler = append(dugumler, uint32(n))
	}
	return shard, dugumler, nil
}

// enAzYuklu, adayları haritada en az shard'a sahip olandan (eşitlikte küçük id)
// başlayarak sıralar. h.mu tutulmalıdır.
func (h *shardHaritasi) enAzYuklu(adaylar []uint32) []uint32 {
	yuk := make(map[uint32]int)
	for _, d := range h.atama {
		for _, id := range d {
			yuk[id]++
		}
	}
	s := append([]uint32(nil), adaylar...)
	sort.Slice(s, func(i, j int) bool {
		if yuk[s[i]] != yuk[s[j]] {
			return yuk[s[i]] < yuk[s[j]]
		}
		return s[i] < s[j]
	})
	return s
}

// adaylar, shard için düğümleri tercih sırasıyla döndürür: önce haritadaki
// canlı sahipler, ardından diğer canlı düğümler (en az yüklüden başlayarak;
// sonradan katılan boş düğümler böylece ilk yedek olur). Shard henüz
// atanmamışsa ve en az R canlı düğüm varsa atama yapılıp diske fsync ile yazılır.
func (h *shardHaritasi) adaylar(shard int, canli []uint32) ([]uint32, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.atama[shard] == nil && len(canli) >= h.kopya {
		secilen := h.enAzYuklu(canli)[:h.kopya]
		sort.Slice(secilen, func(i, j int) bool { return secilen[i] < secilen[j] })
		if err := h.yaz(shard, secilen); err != nil {
			return nil, err
		}
		h.atama[shard] = secilen
	}

	canliMi := make(map[uint32]bool, len(canli))
	for _, id := range canli {
		canliMi[id] = true
	}

	sirali := make([]uint32, 0, len(canli))
	sahip := make(map[uint32]bool)
	for _, id := range h.atama[shard] {
		sahip[id] = true
		if canliMi[id] {
			sirali = append(sirali, id)
		}
	}
	var digerleri []uint32
	for _, id := range canli {
		if !sahip[id] {
			digerleri = append(digerleri, id)
		}
	}
	return append(sirali, h.enAzYuklu(digerleri)...), nil
}

// yaz, bir atama satırını dosyaya ekleyip fsync yapar. h.mu tutulmalıdır.
func (h *shardHaritasi) yaz(shard int, dugumler []uint32) error {
	parcalar := make([]string, len(dugumler))
	for i, d := range dugumler {
		parcalar[i] = strconv.FormatUint(uint64(d), 10)
	}
	satir := fmt.Sprintf("%d %s\n", shard, strings.Join(parcalar, ","))
	if _, err := h.dosya.WriteString(satir); err != nil {
		return err
	}
	return h.dosya.Sync()
}

// ---------------------------------------------------------------------------
// ShardYerlesim
// ---------------------------------------------------------------------------

// ShardYerlesim, kayıtları shard'lara bölüp her kaydı R düğüme yazar.
// Kaydın gerçekte yazıldığı düğümler katalogda tutulur.
type ShardYerlesim struct {
	kume    *Kume
	kopya   int    // R
	veri    string // katalog.log ve shard_haritasi.log'un klasörü
	katalog *Katalog
	harita  *shardHaritasi

	mu        sync.Mutex
	beklemede map[uint64]bool // aynı id ile eşzamanlı Ekle koruması
}

// YeniShardYerlesim, katalogu ve shard haritasını diskten yükleyip yerleşimi hazırlar.
func YeniShardYerlesim(kume *Kume, kopya int, veri string) (*ShardYerlesim, error) {
	if kopya <= 0 {
		kopya = 1
	}
	harita, err := yukleHarita(veri, kopya)
	if err != nil {
		return nil, fmt.Errorf("shard haritası yüklenemedi: %w", err)
	}
	katalog, err := YeniKatalog(veri)
	if err != nil {
		return nil, fmt.Errorf("katalog yüklenemedi: %w", err)
	}
	return &ShardYerlesim{
		kume:      kume,
		kopya:     kopya,
		veri:      veri,
		katalog:   katalog,
		harita:    harita,
		beklemede: make(map[uint64]bool),
	}, nil
}

// kaydet, kaydı tek bir düğüme yazar. Düğümün Kaydet'i idempotent olduğu için
// (aynı id ikinci kez gelirse nil döner) yarım kalmış bir ADD'nin tekrarı sorun olmaz.
func (y *ShardYerlesim) kaydet(ctx context.Context, dugumID uint32, id uint64, metin string, v []byte) bool {
	c, err := y.kume.Istemci(dugumID)
	if err != nil {
		log.Printf("shard: düğüm %d istemcisi alınamadı: %v", dugumID, err)
		return false
	}
	rpcCtx, iptal := context.WithTimeout(ctx, kaydetZamanAsimi)
	defer iptal()

	if _, err := c.Kaydet(rpcCtx, &kumepb.KaydetIstek{Id: id, Metin: metin, Vektor: v}); err != nil {
		log.Printf("shard: düğüm %d Kaydet(id=%d) başarısız: %v", dugumID, id, err)
		return false
	}
	return true
}

// Ekle, kaydı shard'ın sahibi olan R düğüme paralel yazar; başarısız olanların
// yerine sıradaki canlı düğümleri dener. R onay gelince katalog fsync ile yazılır.
func (y *ShardYerlesim) Ekle(ctx context.Context, id uint64, metin string, v []byte) error {
	y.mu.Lock()
	if y.beklemede[id] || y.katalog.VarMi(id) {
		y.mu.Unlock()
		return ErrVar
	}
	y.beklemede[id] = true
	y.mu.Unlock()

	// Katalog yazıldıktan SONRA silinir; böylece VarMi ile beklemede arasında boşluk kalmaz.
	defer func() {
		y.mu.Lock()
		delete(y.beklemede, id)
		y.mu.Unlock()
	}()

	canliUyeler := y.kume.CanliUyeler()
	canli := make([]uint32, len(canliUyeler))
	for i, u := range canliUyeler {
		canli[i] = u.ID
	}
	if len(canli) < y.kopya {
		return ErrYetersizKopya
	}

	adaylar, err := y.harita.adaylar(idShard(id), canli)
	if err != nil {
		log.Printf("shard: harita yazılamadı: %v", err)
		return ErrYetersizKopya
	}

	basarili := make([]uint32, 0, y.kopya)
	siradaki := 0 // adaylar içinde henüz denenmemiş ilk düğüm

	for len(basarili) < y.kopya && siradaki < len(adaylar) && ctx.Err() == nil {
		son := siradaki + (y.kopya - len(basarili))
		if son > len(adaylar) {
			son = len(adaylar)
		}
		grup := adaylar[siradaki:son]
		siradaki = son

		sonucCh := make(chan uint32, len(grup))
		var wg sync.WaitGroup
		for _, dugumID := range grup {
			wg.Add(1)
			go func(dugumID uint32) {
				defer wg.Done()
				if y.kaydet(ctx, dugumID, id, metin, v) {
					sonucCh <- dugumID
				}
			}(dugumID)
		}
		wg.Wait()
		close(sonucCh)

		for d := range sonucCh {
			basarili = append(basarili, d)
		}
	}

	if len(basarili) < y.kopya {
		// Yazılabilen düğümlerdeki kayıt katalogda olmadığı için hiçbir cevapta
		// görünmez; aynı id tekrar eklenirse düğümler idempotent davranır.
		log.Printf("shard: id=%d için %d/%d kopya yazılabildi", id, len(basarili), y.kopya)
		return ErrYetersizKopya
	}

	if err := y.katalog.Ekle(id, basarili); err != nil {
		log.Printf("shard: id=%d kataloğa yazılamadı: %v", id, err)
		return err
	}
	return nil
}

// Getir, kaydın metnini katalogdaki kopyalardan sırayla okur: önce canlı
// görünenler, sonra ölü görünenler (hata dedektörü gecikmiş olabilir).
func (y *ShardYerlesim) Getir(ctx context.Context, id uint64) (string, error) {
	dugumler, varMi := y.katalog.Getir(id)
	if !varMi || len(dugumler) == 0 {
		return "", ErrBulunamadi
	}

	sirali := make([]uint32, 0, len(dugumler))
	var oluler []uint32
	for _, d := range dugumler {
		if u, ok := y.kume.Uye(d); ok && u.Canli {
			sirali = append(sirali, d)
		} else {
			oluler = append(oluler, d)
		}
	}
	sirali = append(sirali, oluler...)

	for _, d := range sirali {
		if ctx.Err() != nil {
			break
		}
		c, err := y.kume.Istemci(d)
		if err != nil {
			continue
		}
		rpcCtx, iptal := context.WithTimeout(ctx, getirZamanAsimi)
		cevap, err := c.Getir(rpcCtx, &kumepb.GetirIstek{Id: id})
		iptal()
		if err != nil {
			log.Printf("shard: düğüm %d Getir(id=%d) başarısız: %v", d, id, err)
			continue
		}
		if !cevap.Bulundu {
			// Düğüm cevap verdi ama kayıt onda yok: diğer kopyaya geç.
			log.Printf("shard: düğüm %d id=%d kaydını bulamadı", d, id)
			continue
		}
		return cevap.Metin, nil
	}
	return "", ErrErisilemez
}

// Sor, sorguyu bütün canlı düğümlere paralel gönderir (scatter), sonuçları
// birleştirir (gather): aynı id bir kez sayılır, katalogda olmayanlar atılır.
func (y *ShardYerlesim) Sor(ctx context.Context, v []byte, k int) ([]vektor.Sonuc, int, int, error) {
	canli := y.kume.CanliUyeler()
	sorgulanan := len(canli)
	if k <= 0 || sorgulanan == 0 {
		return nil, 0, sorgulanan, nil
	}

	ch := make(chan []vektor.Sonuc, sorgulanan) // nil = cevap gelmedi
	var wg sync.WaitGroup

	for _, u := range canli {
		wg.Add(1)
		go func(dugumID uint32) {
			defer wg.Done()
			c, err := y.kume.Istemci(dugumID)
			if err != nil {
				ch <- nil
				return
			}
			rpcCtx, iptal := context.WithTimeout(ctx, araZamanAsimi)
			defer iptal()
			cevap, err := c.Ara(rpcCtx, &kumepb.AraIstek{Vektor: v, K: uint32(k)})
			if err != nil {
				log.Printf("shard: düğüm %d Ara başarısız: %v", dugumID, err)
				ch <- nil
				return
			}
			liste := make([]vektor.Sonuc, 0, len(cevap.Sonuclar)) // boş da olsa nil değil
			for _, s := range cevap.Sonuclar {
				liste = append(liste, vektor.Sonuc{ID: s.Id, Skor: s.Skor, Metin: s.Metin})
			}
			ch <- liste
		}(u.ID)
	}
	wg.Wait()
	close(ch)

	cevapVeren := 0
	gorulen := make(map[uint64]bool)
	var tumu []vektor.Sonuc

	for liste := range ch {
		if liste == nil {
			continue
		}
		cevapVeren++
		for _, s := range liste {
			if gorulen[s.ID] || !y.katalog.VarMi(s.ID) {
				continue
			}
			gorulen[s.ID] = true
			tumu = append(tumu, s)
		}
	}

	return vektor.EnIyiK(tumu, k), cevapVeren, sorgulanan, nil
}

// Toplam, katalogdaki kayıt sayısını döndürür.
func (y *ShardYerlesim) Toplam() int {
	return y.katalog.Toplam()
}