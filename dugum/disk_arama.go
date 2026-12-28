package dugum

import (
	"fmt"
	"os"
	"syscall"
)

const aramaKayitBoyutu = 1544

func mmapVektorDosyasi(
	dosya *os.File,
	uzunluk int64,
) ([]byte, error) {

	if uzunluk < 0 || uzunluk%aramaKayitBoyutu != 0 {
		return nil, fmt.Errorf("gecersiz vektor dosyasi uzunlugu")
	}

	if uzunluk == 0 {
		return nil, nil
	}

	bilgi, err := dosya.Stat()
	if err != nil {
		return nil, err
	}

	if uzunluk > bilgi.Size() {
		return nil, fmt.Errorf("esleme uzunlugu dosya boyutunu asiyor")
	}

	if int64(int(uzunluk)) != uzunluk {
		return nil, fmt.Errorf("esleme uzunlugu cok buyuk")
	}

	return syscall.Mmap(
		int(dosya.Fd()),
		0,
		int(uzunluk),
		syscall.PROT_READ,
		syscall.MAP_SHARED,
	)
}

func munmapVektorDosyasi(alan []byte) error {
	if len(alan) == 0 {
		return nil
	}

	return syscall.Munmap(alan)
}
