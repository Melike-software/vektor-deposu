package dugum

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"vektordeposu/vektor"
)

func TestAcBosKlasor(t *testing.T) {
	klasor := filepath.Join(t.TempDir(), "dugum-1")

	d, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatal(err)
	}
	for _, ad := range []string{"metin.dat", "vektor.dat"} {
		if _, err := os.Stat(filepath.Join(klasor, ad)); err != nil {
			t.Errorf("%s oluşmadı: %v", ad, err)
		}
	}
	if err := d.Kapat(); err != nil {
		t.Fatal(err)
	}
}

func TestKaydet(t *testing.T) {
	klasor := t.TempDir()
	d, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Kapat()

	metin := "Prenses beyaz bir at buldu."
	v := bytes.Repeat([]byte{7}, vektor.Bayt)

	// Aynı id iki kez: ikincisi dosyaya hiçbir şey eklememeli
	for i := 0; i < 2; i++ {
		if err := d.Kaydet(15, metin, v); err != nil {
			t.Fatal(err)
		}
	}

	mb, _ := os.ReadFile(filepath.Join(klasor, "metin.dat"))
	if len(mb) != 16+len(metin) {
		t.Errorf("metin.dat %d bayt, beklenen %d", len(mb), 16+len(metin))
	}

	vb, _ := os.ReadFile(filepath.Join(klasor, "vektor.dat"))
	if len(vb) != 1544 {
		t.Fatalf("vektor.dat %d bayt, beklenen 1544", len(vb))
	}
	if id := binary.LittleEndian.Uint64(vb); id != 15 {
		t.Errorf("vektor.dat id %d, beklenen 15", id)
	}
	if !bytes.Equal(vb[8:], v) {
		t.Error("vektör baytları yanlış")
	}

	// Hatalı girdiler reddedilmeli
	if d.Kaydet(16, metin, v[:10]) == nil {
		t.Error("kısa vektör kabul edildi")
	}
	if d.Kaydet(17, "", v) == nil {
		t.Error("boş metin kabul edildi")
	}
}

func TestGetirVeSayi(t *testing.T) {
	klasor := t.TempDir()
	d, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Kapat()

	v := make([]byte, vektor.Bayt)
	metinler := map[uint64]string{
		1: "Prenses beyaz bir at buldu.",
		2: "Ejderha kuleye uçtu.",
		3: "Şövalye gölü geçti.",
	}
	for id, m := range metinler {
		if err := d.Kaydet(id, m, v); err != nil {
			t.Fatal(err)
		}
	}

	if d.Sayi() != 3 {
		t.Errorf("Sayi %d, beklenen 3", d.Sayi())
	}
	for id, beklenen := range metinler {
		m, bulundu, err := d.Getir(id)
		if err != nil || !bulundu || m != beklenen {
			t.Errorf("Getir(%d) = %q, %v, %v", id, m, bulundu, err)
		}
	}

	// Olmayan kayıt: bulundu=false, ama hata yok
	if _, bulundu, err := d.Getir(99); bulundu || err != nil {
		t.Errorf("Getir(99): bulundu=%v err=%v", bulundu, err)
	}

	// Metnin bir baytını diskte boz: Getir hata vermeli
	f, err := os.OpenFile(filepath.Join(klasor, "metin.dat"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt([]byte{'X'}, d.ofsetler[2]+baslikBoy); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.Getir(2); err == nil {
		t.Error("bozuk kayıt fark edilmedi")
	}
}
