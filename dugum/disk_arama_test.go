package dugum

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestMmapVektorDosyasi(t *testing.T) {

	yol := filepath.Join(t.TempDir(), "vektor.dat")

	veri := make([]byte, aramaKayitBoyutu)
	veri[0] = 42

	err := os.WriteFile(yol, veri, 0600)
	if err != nil {
		t.Fatal(err)
	}

	dosya, err := os.Open(yol)
	if err != nil {
		t.Fatal(err)
	}
	defer dosya.Close()

	alan, err := mmapVektorDosyasi(dosya, int64(len(veri)))
	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		if err := munmapVektorDosyasi(alan); err != nil {
			t.Error(err)
		}
	}()

	if !bytes.Equal(alan, veri) {
		t.Fatal("Eslenen veri dosyadaki veriyle ayni degil")
	}
}

func TestMmapGecersizUzunluk(t *testing.T) {

	_, err := mmapVektorDosyasi(nil, 100)

	if err == nil {
		t.Fatal("Gecersiz uzunluk kabul edildi")
	}
}

func TestMmapBosDosya(t *testing.T) {

	alan, err := mmapVektorDosyasi(nil, 0)

	if err != nil || len(alan) != 0 {
		t.Fatal("Bos dosya islemi basarisiz")
	}

	if err := munmapVektorDosyasi(alan); err != nil {
		t.Fatal(err)
	}
}
