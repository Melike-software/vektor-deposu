package koordinator

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sync"
)

type Katalog struct {
	mu       sync.RWMutex
	dosya    *os.File
	yol      string
	kayitlar map[uint64][]uint32
}

// YeniKatalog, veri klasöründeki katalog.log dosyasını açar,
// çökme sonrası bozuk/yarım son kaydı ftruncate ile keser ve haritayı belleğe yükler.
func YeniKatalog(veri string) (*Katalog, error) {
	if err := os.MkdirAll(veri, 0o755); err != nil {
		return nil, err
	}

	yol := filepath.Join(veri, "katalog.log")
	f, err := os.OpenFile(yol, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}

	k := &Katalog{
		dosya:    f,
		yol:      yol,
		kayitlar: make(map[uint64][]uint32),
	}

	if err := k.kurtarVeYukle(); err != nil {
		_ = f.Close()
		return nil, err
	}

	return k, nil
}

// kurtarVeYukle, katalog.log dosyasını baştan okuyarak geçerli kayıtları yükler.
// Sondaki yarım veya CRC'si bozuk kayıtları ftruncate ile temizler.
func (k *Katalog) kurtarVeYukle() error {
	if _, err := k.dosya.Seek(0, io.SeekStart); err != nil {
		return err
	}

	var gecerliOfset int64
	baslik := make([]byte, 12) // 8 byte id + 4 byte kopyaSayisi

	for {
		_, err := io.ReadFull(k.dosya, baslik)
		if err == io.EOF {
			break
		}
		if err == io.ErrUnexpectedEOF {
			return k.dosyaKes(gecerliOfset)
		}
		if err != nil {
			return err
		}

		id := binary.LittleEndian.Uint64(baslik[0:8])
		kopyaSayisi := binary.LittleEndian.Uint32(baslik[8:12])

		kalanUzunluk := int64(kopyaSayisi)*4 + 4 // dugumler + crc32
		govde := make([]byte, kalanUzunluk)
		_, err = io.ReadFull(k.dosya, govde)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return k.dosyaKes(gecerliOfset)
		}
		if err != nil {
			return err
		}

		dugumBytes := govde[:len(govde)-4]
		okunanCRC := binary.LittleEndian.Uint32(govde[len(govde)-4:])

		h := crc32.NewIEEE()
		_, _ = h.Write(baslik)
		_, _ = h.Write(dugumBytes)
		if h.Sum32() != okunanCRC {
			return k.dosyaKes(gecerliOfset)
		}

		dugumler := make([]uint32, kopyaSayisi)
		for i := uint32(0); i < kopyaSayisi; i++ {
			dugumler[i] = binary.LittleEndian.Uint32(dugumBytes[i*4 : (i+1)*4])
		}

		k.kayitlar[id] = dugumler
		gecerliOfset += int64(len(baslik)) + kalanUzunluk
	}

	_, err := k.dosya.Seek(gecerliOfset, io.SeekStart)
	return err
}

func (k *Katalog) dosyaKes(ofset int64) error {
	if err := k.dosya.Truncate(ofset); err != nil {
		return err
	}
	if err := k.dosya.Sync(); err != nil {
		return err
	}
	_, err := k.dosya.Seek(ofset, io.SeekStart)
	return err
}

// VarMi, id'nin katalogda olup olmadığını döner.
func (k *Katalog) VarMi(id uint64) bool {
	k.mu.RLock()
	defer k.mu.RUnlock()
	_, ok := k.kayitlar[id]
	return ok
}

// Getir, id'nin kayıtlı olduğu düğüm ID'lerinin kopyasını döner.
func (k *Katalog) Getir(id uint64) ([]uint32, bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	dugumler, ok := k.kayitlar[id]
	if !ok {
		return nil, false
	}
	kopya := make([]uint32, len(dugumler))
	copy(kopya, dugumler)
	return kopya, true
}

// Ekle, kaydı katalog.log sonuna yazar, fsync yapar ve ardından bellekte görünür kılar.
func (k *Katalog) Ekle(id uint64, dugumler []uint32) error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if _, varMi := k.kayitlar[id]; varMi {
		return ErrVar
	}

	bufLen := 8 + 4 + len(dugumler)*4 + 4
	buf := make([]byte, bufLen)

	binary.LittleEndian.PutUint64(buf[0:8], id)
	binary.LittleEndian.PutUint32(buf[8:12], uint32(len(dugumler)))

	ofset := 12
	for _, d := range dugumler {
		binary.LittleEndian.PutUint32(buf[ofset:ofset+4], d)
		ofset += 4
	}

	checksum := crc32.ChecksumIEEE(buf[:ofset])
	binary.LittleEndian.PutUint32(buf[ofset:ofset+4], checksum)

	if _, err := k.dosya.Write(buf); err != nil {
		return fmt.Errorf("katalog yazma hatası: %w", err)
	}

	if err := k.dosya.Sync(); err != nil {
		return fmt.Errorf("katalog fsync hatası: %w", err)
	}

	kopya := make([]uint32, len(dugumler))
	copy(kopya, dugumler)
	k.kayitlar[id] = kopya
	return nil
}

// Toplam, katalogdaki kayıt sayısını döner.
func (k *Katalog) Toplam() int {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return len(k.kayitlar)
}

// Kapat, açık dosya tanımlayıcısını kapatır.
func (k *Katalog) Kapat() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.dosya.Close()
}