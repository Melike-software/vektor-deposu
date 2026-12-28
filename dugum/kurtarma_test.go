package dugum

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"vektordeposu/vektor"
)

var testVektoru = make([]byte, vektor.Bayt)

func ac(t *testing.T, klasor string) *DiskDepo {
	t.Helper()
	d, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func testMetni(id uint64) string { return fmt.Sprintf("Cümle %d: ejderha uçtu.", id) }

// ucKayitli, içinde 1, 2, 3 numaralı kayıtlar olan kapalı bir depo hazırlar.
func ucKayitli(t *testing.T) string {
	t.Helper()
	klasor := t.TempDir()
	d := ac(t, klasor)
	for id := uint64(1); id <= 3; id++ {
		if err := d.Kaydet(id, testMetni(id), testVektoru); err != nil {
			t.Fatal(err)
		}
	}
	d.Kapat()
	return klasor
}

func sonaEkle(t *testing.T, klasor, ad string, b []byte) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(klasor, ad), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(b); err != nil {
		t.Fatal(err)
	}
}

// Her senaryo, 4 numaralı kayıt yazılırken farklı bir anda çökmeyi taklit eder.
func TestKurtarma(t *testing.T) {
	m := metinKaydi(4, testMetni(4))
	v := vektorKaydi(4, testVektoru)
	bozuk := append([]byte{}, m...)
	bozuk[len(bozuk)-1] ^= 0xff

	senaryolar := []struct {
		ad            string
		metin, vektor []byte
	}{
		{"temiz kapanış", nil, nil},
		{"yarım başlık", m[:5], nil},
		{"yarım metin", m[:20], nil},
		{"CRC tutmuyor", bozuk, nil},
		{"metin var vektör yok", m, nil},
		{"metin var vektör yarım", m, v[:700]},
	}
	for _, s := range senaryolar {
		t.Run(s.ad, func(t *testing.T) {
			klasor := ucKayitli(t)
			sonaEkle(t, klasor, "metin.dat", s.metin)
			sonaEkle(t, klasor, "vektor.dat", s.vektor)

			d := ac(t, klasor)
			if d.Sayi() != 3 {
				t.Fatalf("Sayi %d, beklenen 3", d.Sayi())
			}
			if _, bulundu, _ := d.Getir(4); bulundu {
				t.Error("onaylanmamış kayıt görünüyor")
			}
			// Kurtarmadan sonra yeni kayıt eklenebilmeli
			if err := d.Kaydet(4, testMetni(4), testVektoru); err != nil {
				t.Fatal(err)
			}
			d.Kapat()

			d = ac(t, klasor)
			defer d.Kapat()
			for id := uint64(1); id <= 4; id++ {
				if got, _, err := d.Getir(id); err != nil || got != testMetni(id) {
					t.Errorf("Getir(%d) = %q, %v", id, got, err)
				}
			}
		})
	}
}

// Onaylanmış bir kayıt bozulduysa sessizce silmek yerine hata verilmeli.
func TestOrtaBozulma(t *testing.T) {
	klasor := ucKayitli(t)
	yol := filepath.Join(klasor, "metin.dat")
	b, err := os.ReadFile(yol)
	if err != nil {
		t.Fatal(err)
	}
	b[baslikBoy] ^= 0xff // ilk kaydın metni
	if err := os.WriteFile(yol, b, 0o644); err != nil {
		t.Fatal(err)
	}

	if d, err := AcDiskDepo(klasor); err == nil {
		d.Kapat()
		t.Fatal("orta bozulma fark edilmedi")
	}
	if son, _ := os.ReadFile(yol); len(son) != len(b) {
		t.Error("hatalı dosya kesilmiş, veri kaybı var")
	}
}
