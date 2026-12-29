package dugum

// ★★★ BU DOSYA SİZİN YAZACAĞINIZ KISIMDIR (Görev A: sistem çağrılarıyla diske yazma) ★★★
//
// DiskDepo, Depo arayüzünü (depo.go) diske yazarak gerçekleştirmektedir. Düğüm
// "-depo disk" parametresiyle (docker-compose.yml'de DEPO=disk) bu depoyu kullanmaktadır.
// Bütün ayrıntılar ödev dokümanının "Görev A" bölümündedir. Özet:
//
// DOSYALAR (veri klasöründe, ikisi de yalnızca sona ekleme ile yazılmaktadır):
//
//	metin.dat   [id: uint64][uzunluk: uint32][crc32: uint32][metin: uzunluk bayt]
//	vektor.dat  [id: uint64][384 × float32]            (sabit 1544 bayt)
//
//	Bütün sayılar little-endian'dır. crc32, metin baytlarının IEEE CRC32 değeridir.
//
// KAYDET (yazma sırası değiştirilmemelidir):
//
//  1. metin.dat sonuna ekleyiniz → fsync
//  2. vektor.dat sonuna ekleyiniz → fsync
//  3. Ancak bundan sonra nil döndürünüz.
//
//	Aynı id ikinci kez gelirse diske yazmadan nil döndürünüz.
//
// AÇILIŞ (kill -9 sonrası kurtarma):
//
//  1. metin.dat'ı baştan okuyunuz, her kaydın CRC'sini doğrulayınız ve bellekte
//     id → dosya ofseti haritasını kurunuz. Sondaki yarım ya da bozuk kaydı
//     ftruncate ile kesiniz.
//  2. vektor.dat boyutu 1544'ün katı değilse sondaki yarım kaydı kesiniz.
//     (metin.dat'ta olmayan id'lerin vektörleri ne olacak? Kurgulayınız.)
//  3. vektor.dat'ı mmap ile belleğe eşleyiniz.
//
// ARA:
//
//	mmap edilmiş vektor.dat üzerinde brute-force iç çarpım yapınız (vektor.IcCarpim,
//	vektor.EnIyiK hazırdır). Dosya büyüdükçe eşlemenin nasıl genişletileceğini
//	kurgulayınız ve README'de açıklayınız. Ara sürerken Kaydet gelebilmektedir.
//
// Kullanılabilecek paketler: os, syscall, golang.org/x/sys/unix, encoding/binary,
// hash/crc32, sync. Hazır veritabanı kütüphanesi kullanılamaz.

import (
	"bufio"           // NewReader
	"encoding/binary" // LittleEndian
	"errors"          // New, Join
	"fmt"             // Errorf
	"hash/crc32"      // ChecksumIEEE
	"io"              // ReadFull, NewSectionReader
	"os"              // OpenFile, MkdirAll
	"path/filepath"   // Join
	"sync"            // RWMutex

	"vektordeposu/vektor" // Sonuc, Bayt
)

const (
	baslikBoy      = 16              // id (8) + uzunluk (4) + crc (4)
	vektorKayitBoy = 8 + vektor.Bayt // id (8) + vektör (1536) = 1544
	enUzunMetin    = 4096            // bayt
)

type DiskDepo struct {
	klasor string

	mu sync.RWMutex // dosyaları, ofsetleri ve sağlam kayıt sınırlarını korur

	metinDosya  *os.File // metin.dat
	vektorDosya *os.File // vektor.dat

	ofsetler  map[uint64]int64 // id → metin.dat içindeki başlangıç
	metinSon  int64            // metin.dat'ın sağlam son konumu
	vektorSon int64            // vektor.dat'ın sağlam son konumu
	hata      error            // yazma/fsync hatası olduysa yeni kayıt alınmaz

	// TODO (Üye 2): Eşlemenin ömrünü tarama boyunca koru. (Uygulandı.)
	// İki kilit birlikte gerektiğinde sıra: eslemeMu, sonra mu.
	eslemeMu sync.RWMutex
	esleme   []byte // mmap edilmiş vektor.dat (Üye 2)
	kapali   bool   // iki kilit altında yazılır; okumak için biri yeterlidir
}

// AcDiskDepo, klasördeki dosyaları açmakta (yoksa oluşturmakta), kurtarma
// adımlarını uygulamakta ve depoyu kullanıma hazırlamaktadır.
func AcDiskDepo(klasor string) (*DiskDepo, error) {
	if err := os.MkdirAll(klasor, 0o755); err != nil {
		return nil, err
	}

	bayrak := os.O_RDWR | os.O_CREATE | os.O_APPEND
	m, err := os.OpenFile(filepath.Join(klasor, "metin.dat"), bayrak, 0o644)
	if err != nil {
		return nil, err
	}
	v, err := os.OpenFile(filepath.Join(klasor, "vektor.dat"), bayrak, 0o644)
	if err != nil {
		m.Close()
		return nil, err
	}

	d := &DiskDepo{
		klasor:      klasor,
		metinDosya:  m,
		vektorDosya: v,
		ofsetler:    map[uint64]int64{},
	}

	if err := klasorSync(klasor); err != nil {
		d.Kapat()
		return nil, err
	}

	if err := d.kurtar(); err != nil {
		d.Kapat()
		return nil, err
	}

	// TODO (Üye 2): Kurtarma sonrasında vektor.dat dosyasını mmap et. (Uygulandı.)
	// Eşleme için yalnızca doğrulanmış tam kayıtların uzunluğunu kullan.
	d.esleme, err = mmapVektorDosyasi(d.vektorDosya, d.vektorSon)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("vektor.dat belleğe eşlenemedi: %w", err), d.Kapat())
	}
	return d, nil
}

// klasorSync, yeni oluşan dosyaların klasördeki adlarını da kalıcı yapar.
func klasorSync(klasor string) error {
	k, err := os.Open(klasor)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.Sync()
}

func (d *DiskDepo) Kaydet(id uint64, metin string, v []byte) error {
	// 1. Girdiyi doğrula
	if len(v) != vektor.Bayt {
		return vektor.ErrBoyut
	}
	if len(metin) == 0 || len(metin) > enUzunMetin {
		return errors.New("metin 1-4096 bayt olmalıdır")
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.kapali {
		return os.ErrClosed
	}

	// 2. Zaten varsa yazmadan başarılı dön (idempotent)
	if _, var_ := d.ofsetler[id]; var_ {
		return nil
	}
	// 3. Daha önce yazma hatası olduysa yeni kayıt alma
	if d.hata != nil {
		return d.hata
	}

	// 4. metin.dat → fsync
	mk := metinKaydi(id, metin)
	if err := yazVeSync(d.metinDosya, mk); err != nil {
		d.hata = fmt.Errorf("metin.dat yazılamadı: %w", err)
		return d.hata
	}
	// 5. vektor.dat → fsync
	vk := vektorKaydi(id, v)
	if err := yazVeSync(d.vektorDosya, vk); err != nil {
		d.hata = fmt.Errorf("vektor.dat yazılamadı: %w", err)
		return d.hata
	}

	// 6. İkisi de diskte: kaydı görünür yap
	d.ofsetler[id] = d.metinSon
	d.metinSon += int64(len(mk))
	d.vektorSon += int64(len(vk))
	return nil
}

// yazVeSync, baytları dosyanın sonuna ekler ve diske inmesini bekler.
func yazVeSync(f *os.File, b []byte) error {
	if _, err := f.Write(b); err != nil {
		return err
	}
	return f.Sync()
}

// metinKaydi: [id 8][uzunluk 4][crc 4][metin]
func metinKaydi(id uint64, metin string) []byte {
	b := make([]byte, baslikBoy+len(metin))
	binary.LittleEndian.PutUint64(b[0:], id)
	binary.LittleEndian.PutUint32(b[8:], uint32(len(metin)))
	binary.LittleEndian.PutUint32(b[12:], crc32.ChecksumIEEE([]byte(metin)))
	copy(b[baslikBoy:], metin)
	return b
}

// vektorKaydi: [id 8][vektör 1536]
func vektorKaydi(id uint64, v []byte) []byte {
	b := make([]byte, vektorKayitBoy)
	binary.LittleEndian.PutUint64(b[0:], id)
	copy(b[8:], v)
	return b
}
func (d *DiskDepo) Getir(id uint64) (string, bool, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.kapali {
		return "", false, os.ErrClosed
	}
	return d.getirKilitsiz(id)
}

// getirKilitsiz kilit almaz; çağıran RLock ya da Lock tutuyor olmalıdır.
func (d *DiskDepo) getirKilitsiz(id uint64) (string, bool, error) {
	ofset, var_ := d.ofsetler[id]
	if !var_ {
		return "", false, nil // kayıt yok: bu bir hata değildir
	}

	// Başlığı oku
	baslik := make([]byte, baslikBoy)
	if _, err := d.metinDosya.ReadAt(baslik, ofset); err != nil {
		return "", false, fmt.Errorf("kayıt %d başlığı okunamadı: %w", id, err)
	}
	uzunluk := binary.LittleEndian.Uint32(baslik[8:])
	crc := binary.LittleEndian.Uint32(baslik[12:])
	if binary.LittleEndian.Uint64(baslik[0:]) != id || uzunluk == 0 || uzunluk > enUzunMetin {
		return "", false, fmt.Errorf("kayıt %d başlığı bozuk", id)
	}

	// Metni oku ve CRC'yi doğrula
	metin := make([]byte, uzunluk)
	if _, err := d.metinDosya.ReadAt(metin, ofset+baslikBoy); err != nil {
		return "", false, fmt.Errorf("kayıt %d metni okunamadı: %w", id, err)
	}
	if crc32.ChecksumIEEE(metin) != crc {
		return "", false, fmt.Errorf("kayıt %d bozuk: CRC tutmuyor", id)
	}
	return string(metin), true, nil
}

// eslemeyiBuyut eski eşlemeyi kullanan aramalar bitene kadar bekler.
// Kaydet, eslemeMu almaz: tarama boyunca dosyanın sonuna ekleme yapılabilir.
func (d *DiskDepo) eslemeyiBuyut(son int64) error {
	d.eslemeMu.Lock()
	defer d.eslemeMu.Unlock()

	if d.kapali {
		return os.ErrClosed
	}
	// Kilidi beklerken başka bir arama yeterince büyük bir eşleme açmış olabilir.
	if int64(len(d.esleme)) >= son {
		return nil
	}

	// Yeni mmap başarısız olursa mevcut eşleme geçerli kalsın.
	yeni, err := mmapVektorDosyasi(d.vektorDosya, son)
	if err != nil {
		return fmt.Errorf("vektor.dat eşlemesi büyütülemedi: %w", err)
	}
	if err := munmapVektorDosyasi(d.esleme); err != nil {
		return errors.Join(err, munmapVektorDosyasi(yeni))
	}
	d.esleme = yeni
	return nil
}

// Ara yalnızca başlangıçta iki fsync'i de bitmiş olan kayıtları tarar.
// Sonradan eklenen kayıtları bir sonraki arama görecektir.
func (d *DiskDepo) Ara(sorgu []float32, k int) ([]vektor.Sonuc, error) {
	// TODO
	// TODO (Üye 2): mmap ile arama, eşlemeyi büyütme ve eşzamanlı Kaydet.
	// Uygulandı. Bu notlar inceleme sırasında ilgili yerleri bulmak için duruyor.
	if len(sorgu) != vektor.Boyut {
		return nil, vektor.ErrBoyut
	}
	if k <= 0 {
		return nil, errors.New("k pozitif olmalıdır")
	}

	// Yazma kilidini bütün tarama boyunca tutma. Sağlam sınırı almak yeterli:
	// Kaydet eski kayıtları değiştirmez, yalnızca sona ekler.
	d.mu.RLock()
	son := d.vektorSon
	d.mu.RUnlock()

	d.eslemeMu.RLock()
	if int64(len(d.esleme)) < son {
		// RWMutex'te okuma kilidinden doğrudan yazma kilidine geçilemez.
		d.eslemeMu.RUnlock()
		if err := d.eslemeyiBuyut(son); err != nil {
			return nil, err
		}
		d.eslemeMu.RLock()
	}
	defer d.eslemeMu.RUnlock()

	// Kilit geçişi sırasında Kapat çalışmış olabilir.
	if d.kapali {
		return nil, os.ErrClosed
	}
	if son == 0 {
		return []vektor.Sonuc{}, nil
	}

	// Başka bir arama daha büyük bir alan eşlemiş olsa bile kendi sınırımızda dur.
	sonuclar, err := enYakinVektorler(d.esleme[:son], sorgu, k)
	if err != nil {
		return nil, err
	}
	for i := range sonuclar {
		id := sonuclar[i].ID
		metin, bulundu, err := d.Getir(id)
		if err != nil {
			return nil, err
		}
		if !bulundu {
			return nil, fmt.Errorf("vektör %d için metin bulunamadı", id)
		}
		sonuclar[i].Metin = metin
	}
	return sonuclar, nil
}

// enYakinVektorler her vektörü tarar; yalnızca en iyi k adayın metni okunur.
// Kayıt: [8 bayt ID][384 adet little-endian float32]. Boyut açılışta ve
// her yeni eşlemede doğrulanır. Sorgunun boyutu ve k, Ara'da kontrol edilir.
func enYakinVektorler(alan []byte, sorgu []float32, k int) ([]vektor.Sonuc, error) {
	n := len(alan) / vektorKayitBoy
	k = min(k, n)
	if k == 0 {
		return nil, nil
	}

	// Bir milyon sonucu birden bellekte tutma. Her blokta yalnızca ilk k
	// adayı sakla: elenen bir kaydın önünde zaten en az k daha iyi kayıt var.
	kapasite := k + min(max(k, 256), n-k)
	adaylar := make([]vektor.Sonuc, 0, kapasite)
	elemeYapildi := false
	for len(alan) > 0 {
		kayit := alan[:vektorKayitBoy]
		alan = alan[vektorKayitBoy:]
		id := binary.LittleEndian.Uint64(kayit[:8])
		// Kaydın kalan kısmı tam olarak vektor.Bayt uzunluğundadır.
		v, err := vektor.Coz(kayit[8:])
		if err != nil {
			return nil, err
		}
		skor := vektor.IcCarpim(sorgu, v)

		// İlk elemeden sonra k-1'deki aday, ilk k için alt sınırdır.
		// Aynı skorda küçük ID önce gelir. Eşik her elemede iyileşebilir.
		if elemeYapildi {
			esik := adaylar[k-1]
			if skor < esik.Skor || (skor == esik.Skor && id > esik.ID) {
				continue
			}
		}
		adaylar = append(adaylar, vektor.Sonuc{ID: id, Skor: skor})
		if len(adaylar) == kapasite {
			adaylar = vektor.EnIyiK(adaylar, k)
			elemeYapildi = true
		}
	}
	return vektor.EnIyiK(adaylar, k), nil
}

func (d *DiskDepo) Sayi() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.ofsetler)
}

func (d *DiskDepo) Kapat() error {
	// TODO (Üye 2): munmap
	// Uygulandı. Önce aramaların bitmesini bekle; Ara, Getir için mu alabilir.
	d.eslemeMu.Lock()
	defer d.eslemeMu.Unlock()

	if d.kapali {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.kapali = true

	err := munmapVektorDosyasi(d.esleme)
	d.esleme = nil
	return errors.Join(err, d.metinDosya.Close(), d.vektorDosya.Close())
}

// metinYeri, bir kaydın metin.dat içindeki yeridir: [bas, son)
type metinYeri struct {
	id       uint64
	bas, son int64
}

// metinTara, metin.dat'ı baştan okur ve sağlam kayıtların yerlerini döndürür.
// Yarım ya da bozuk bir kayda rastlarsa orada durur ve bozukVar=true döner.
func metinTara(f *os.File) (yerler []metinYeri, bozukVar bool, err error) {
	bilgi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	boy := bilgi.Size()
	r := bufio.NewReader(io.NewSectionReader(f, 0, boy))
	baslik := make([]byte, baslikBoy)

	var ofset int64
	for ofset < boy {
		// Başlık tam mı?
		if boy-ofset < baslikBoy {
			return yerler, true, nil
		}
		if _, err := io.ReadFull(r, baslik); err != nil {
			return nil, false, err
		}
		id := binary.LittleEndian.Uint64(baslik[0:])
		uzunluk := int64(binary.LittleEndian.Uint32(baslik[8:]))
		crc := binary.LittleEndian.Uint32(baslik[12:])

		// Uzunluk geçerli mi, metnin tamamı dosyada mı?
		son := ofset + baslikBoy + uzunluk
		if uzunluk == 0 || uzunluk > enUzunMetin || son > boy {
			return yerler, true, nil
		}
		metin := make([]byte, uzunluk)
		if _, err := io.ReadFull(r, metin); err != nil {
			return nil, false, err
		}
		if crc32.ChecksumIEEE(metin) != crc {
			return yerler, true, nil
		}

		yerler = append(yerler, metinYeri{id: id, bas: ofset, son: son})
		ofset = son
	}
	return yerler, false, nil
}

// kurtar, iki dosyayı uzlaştırır ve haritayı kurar. Yalnızca açılışta çağrılır.
func (d *DiskDepo) kurtar() error {
	// 1. metin.dat'ı tara
	yerler, bozukVar, err := metinTara(d.metinDosya)
	if err != nil {
		return err
	}

	// 2. vektor.dat'ta kaç TAM kayıt var? (sondaki yarım kayıt sayılmaz)
	bilgi, err := d.vektorDosya.Stat()
	if err != nil {
		return err
	}
	tam := int(bilgi.Size() / vektorKayitBoy)

	// 3. Normal bir çökmede metin, vektörden en fazla 1 kayıt ileridedir.
	metinSayisi := len(yerler)
	if bozukVar {
		metinSayisi++
	}
	if len(yerler) < tam || metinSayisi > tam+1 {
		return fmt.Errorf("%s bozuk: metin.dat'ta %d sağlam kayıt, vektor.dat'ta %d kayıt var",
			d.klasor, len(yerler), tam)
	}

	// 4. İki dosyada id'ler aynı sırada mı? Haritayı kur.
	idBayt := make([]byte, 8)
	for i := 0; i < tam; i++ {
		if _, err := d.vektorDosya.ReadAt(idBayt, int64(i)*vektorKayitBoy); err != nil {
			return err
		}
		id := binary.LittleEndian.Uint64(idBayt)
		if id != yerler[i].id {
			return fmt.Errorf("%s bozuk: %d. kayıtta id'ler farklı (%d, %d)", d.klasor, i, yerler[i].id, id)
		}
		if _, var_ := d.ofsetler[id]; var_ {
			return fmt.Errorf("%s bozuk: id %d iki kez yazılmış", d.klasor, id)
		}
		d.ofsetler[id] = yerler[i].bas
		d.metinSon = yerler[i].son
	}
	d.vektorSon = int64(tam) * vektorKayitBoy

	// 5. Onaylanmamış artıkları kes
	if err := kesVeSync(d.metinDosya, d.metinSon); err != nil {
		return err
	}
	return kesVeSync(d.vektorDosya, d.vektorSon)
}

// kesVeSync, dosya boy'dan uzunsa fazlasını keser ve diske inmesini bekler.
func kesVeSync(f *os.File, boy int64) error {
	bilgi, err := f.Stat()
	if err != nil {
		return err
	}
	if bilgi.Size() == boy {
		return nil
	}
	if err := f.Truncate(boy); err != nil {
		return err
	}
	return f.Sync()
}
