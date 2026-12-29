package dugum

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"vektordeposu/vektor"
)

// Testler her seferinde ayrı bir geçici depo kullanır; gerçek veriye dokunmaz.
func uye2Depo(t *testing.T, klasor string) *DiskDepo {
	t.Helper()
	d, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Kapat(); err != nil {
			t.Error(err)
		}
	})
	return d
}

func uye2Vektor(i int, isaret float32) []float32 {
	v := make([]float32, vektor.Boyut)
	v[i] = isaret
	return v
}

func uye2Ekle(t *testing.T, d *DiskDepo, id uint64, metin string, v []float32) {
	t.Helper()
	if err := d.Kaydet(id, metin, vektor.Kodla(v)); err != nil {
		t.Fatal(err)
	}
}

func TestUye2BosVeGecersiz(t *testing.T) {
	d := uye2Depo(t, t.TempDir())
	q := uye2Vektor(0, 1)
	if s, err := d.Ara(q, 10); err != nil || len(s) != 0 {
		t.Fatalf("boş depoda sonuç: %+v; hata: %v", s, err)
	}
	if _, err := d.Ara(q[1:], 1); !errors.Is(err, vektor.ErrBoyut) {
		t.Fatalf("eksik boyutta sorgu için hata: %v", err)
	}
	for _, k := range []int{0, -1} {
		if _, err := d.Ara(q, k); err == nil {
			t.Fatalf("k=%d için hata bekleniyordu", k)
		}
	}
}

func TestUye2BuyumeVeYenidenAcma(t *testing.T) {
	klasor := t.TempDir()
	d := uye2Depo(t, klasor)
	q := uye2Vektor(0, 1)

	uye2Ekle(t, d, 8, "Eski kayıt", uye2Vektor(1, 1))
	s, err := d.Ara(q, 1)
	if err != nil || len(s) != 1 || s[0].ID != 8 || s[0].Skor != 0 {
		t.Fatalf("ilk arama: %+v; hata: %v", s, err)
	}

	// Depoyu kapatmadan yeni kaydın ilk sıraya geçtiğini doğrula.
	uye2Ekle(t, d, 3, "Yeni kayıt", q)
	kontrol := func() {
		t.Helper()
		s, err := d.Ara(q, 1)
		if err != nil || len(s) != 1 || s[0].ID != 3 ||
			s[0].Skor != 1 || s[0].Metin != "Yeni kayıt" {
			t.Fatalf("yeni kayıt bulunamadı: %+v; hata: %v", s, err)
		}
	}
	kontrol()
	if err := d.Kapat(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Ara(q, 1); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("kapanıştan sonra beklenmeyen hata: %v", err)
	}
	d = uye2Depo(t, klasor)
	kontrol()
}

func TestUye2EsitSkorVeNegatifSkor(t *testing.T) {
	d := uye2Depo(t, t.TempDir())
	q := uye2Vektor(0, 1)
	uye2Ekle(t, d, 9, "Dokuz", q)
	uye2Ekle(t, d, 4, "Dört", q)
	uye2Ekle(t, d, 2, "İki", uye2Vektor(0, -1))
	s, err := d.Ara(q, 50)
	if err != nil || len(s) != 3 || s[0].ID != 4 || s[1].ID != 9 ||
		s[2].ID != 2 || s[2].Skor != -1 || s[0].Metin != "Dört" {
		t.Fatalf("sıra 4, 9, 2 olmalıydı: %+v; hata: %v", s, err)
	}
}

// Birden çok eleme turu olsun. En küçük ID'ler dosyanın sonunda bulunuyor.
func TestUye2BloklarArasiSiralama(t *testing.T) {
	d := uye2Depo(t, t.TempDir())
	q := uye2Vektor(0, 1)
	for id := 530; id > 0; id-- {
		uye2Ekle(t, d, uint64(id), fmt.Sprint(id), q)
	}
	s, err := d.Ara(q, 3)
	if err != nil || len(s) != 3 || s[0].ID != 1 || s[1].ID != 2 || s[2].ID != 3 {
		t.Fatalf("ilk üç kayıt 1, 2, 3 olmalıydı: %+v; hata: %v", s, err)
	}
}

func TestUye2EszamanliAraKaydet(t *testing.T) {
	d := uye2Depo(t, t.TempDir())
	q := uye2Vektor(0, 1)
	uye2Ekle(t, d, 50, "50", q)
	if _, err := d.Ara(q, 1); err != nil {
		t.Fatal(err)
	}

	basla := make(chan struct{})
	bitti := make(chan struct{})
	var grup sync.WaitGroup
	for i := 0; i < 3; i++ {
		grup.Add(1)
		go func() {
			defer grup.Done()
			<-basla
			for {
				s, err := d.Ara(q, 3)
				if err != nil || len(s) == 0 || len(s) > 3 {
					t.Errorf("eşzamanlı arama: %+v, %v", s, err)
					return
				}
				for j, kayit := range s {
					if kayit.Skor != 1 || kayit.Metin != fmt.Sprint(kayit.ID) ||
						(j > 0 && s[j-1].ID >= kayit.ID) {
						t.Errorf("tutarsız sonuç: %+v", s)
						return
					}
				}
				select {
				case <-bitti:
					return
				default:
				}
			}
		}()
	}
	close(basla)
	for id := 49; id > 0; id-- {
		if err := d.Kaydet(uint64(id), fmt.Sprint(id), vektor.Kodla(q)); err != nil {
			t.Error(err)
			break
		}
	}
	close(bitti)
	grup.Wait()
	s, err := d.Ara(q, 3)
	if err != nil || len(s) != 3 || s[0].ID != 1 || s[1].ID != 2 || s[2].ID != 3 {
		t.Fatalf("yazma sonrası: %+v, %v", s, err)
	}
}
