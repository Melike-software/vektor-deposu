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
	"encoding/binary" // LittleEndian
	"errors"          // New, Join
	"fmt"             // Errorf
	"hash/crc32"      // ChecksumIEEE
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

	mu sync.RWMutex // aşağıdaki bütün alanları korur

	metinDosya  *os.File // metin.dat
	vektorDosya *os.File // vektor.dat

	ofsetler  map[uint64]int64 // id → metin.dat içindeki başlangıç
	metinSon  int64            // metin.dat'ın sağlam son konumu
	vektorSon int64            // vektor.dat'ın sağlam son konumu
	hata      error            // yazma/fsync hatası olduysa yeni kayıt alınmaz

	esleme []byte // mmap edilmiş vektor.dat (Üye 2)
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

	// TODO (7. adım): kurtarma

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

func (d *DiskDepo) Ara(sorgu []float32, k int) ([]vektor.Sonuc, error) {
	// TODO
	return nil, ErrYapilmadi
}

func (d *DiskDepo) Sayi() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.ofsetler)
}

func (d *DiskDepo) Kapat() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	// TODO (Üye 2): munmap
	return errors.Join(d.metinDosya.Close(), d.vektorDosya.Close())
}
