package koordinator

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestIdShardAralikVeDagilim(t *testing.T) {
	sayac := make([]int, shardSayisi)
	const n = 6400

	// Düzenli artan (100'ün katı) ID'lerin bile tüm shard'lara yayıldığını doğrula.
	for i := uint64(0); i < n; i++ {
		id := i * 100
		s := idShard(id)
		if s < 0 || s >= shardSayisi {
			t.Fatalf("idShard(%d) aralık dışında: %d", id, s)
		}
		if idShard(id) != s {
			t.Fatalf("idShard(%d) deterministik değil", id)
		}
		sayac[s]++
	}

	// Beklenen ortalama: 6400 / 64 = 100. Her shard makul bir aralıkta olmalı.
	for s, adet := range sayac {
		if adet < 60 || adet > 140 {
			t.Errorf("shard %d dengesiz dağıldı: %d (beklenen ~100)", s, adet)
		}
	}
}

func TestHaritaSatiriCoz(t *testing.T) {
	gecerli := []struct {
		satir    string
		shard    int
		dugumler []uint32
	}{
		{"0 1,2", 0, []uint32{1, 2}},
		{"63 5,2,1", 63, []uint32{5, 2, 1}},
		{"12   3,4", 12, []uint32{3, 4}},
	}

	for _, tc := range gecerli {
		s, d, err := haritaSatiriCoz(tc.satir)
		if err != nil {
			t.Fatalf("haritaSatiriCoz(%q) beklenmeyen hata: %v", tc.satir, err)
		}
		if s != tc.shard || !reflect.DeepEqual(d, tc.dugumler) {
			t.Errorf("haritaSatiriCoz(%q) = (%d, %v), beklenen (%d, %v)", tc.satir, s, d, tc.shard, tc.dugumler)
		}
	}

	hatali := []string{
		"",
		"0",
		"0 1,2 fazla",
		"-1 1,2",
		"64 1,2",
		"abc 1,2",
		"5 1,x",
	}

	for _, satir := range hatali {
		if _, _, err := haritaSatiriCoz(satir); err == nil {
			t.Errorf("haritaSatiriCoz(%q) hata döndürmeliydi", satir)
		}
	}
}

func TestShardHaritasiDengeliAtamaVeKalicilik(t *testing.T) {
	klasor := t.TempDir()
	h, err := yukleHarita(klasor, 2)
	if err != nil {
		t.Fatalf("yukleHarita başarısız: %v", err)
	}

	canli := []uint32{1, 2, 3, 4, 5}
	yuk := make(map[uint32]int)

	for s := 0; s < shardSayisi; s++ {
		adaylar, err := h.adaylar(s, canli)
		if err != nil {
			t.Fatalf("shard %d adaylar hatası: %v", s, err)
		}
		if len(adaylar) != len(canli) {
			t.Fatalf("shard %d için %d aday bekleniyordu, gelen: %d", s, len(canli), len(adaylar))
		}
		// İlk R düğümün benzersiz olduğunu ve atandığını doğrula.
		if adaylar[0] == adaylar[1] {
			t.Fatalf("shard %d için aynı düğüme iki kopya atandı: %d", s, adaylar[0])
		}
		yuk[h.atama[s][0]]++
		yuk[h.atama[s][1]]++
	}

	// 64 shard * 2 kopya = 128 slot; 5 düğüme 25 veya 26 olarak dağılmalı.
	for _, id := range canli {
		if yuk[id] != 25 && yuk[id] != 26 {
			t.Errorf("düğüm %d dengesiz shard aldı: %d (beklenen 25 veya 26)", id, yuk[id])
		}
	}

	h.dosya.Close()

	// Yeniden yüklemede aynı atamaların korunduğunu doğrula.
	h2, err := yukleHarita(klasor, 2)
	if err != nil {
		t.Fatalf("yukleHarita (tekrar) başarısız: %v", err)
	}
	defer h2.dosya.Close()

	for s := 0; s < shardSayisi; s++ {
		if !reflect.DeepEqual(h.atama[s], h2.atama[s]) {
			t.Fatalf("shard %d kalıcılık uyuşmazlığı: eski=%v, yeni=%v", s, h.atama[s], h2.atama[s])
		}
	}
}

func TestShardHaritasiYarimSatirKurtarma(t *testing.T) {
	klasor := t.TempDir()
	yol := filepath.Join(klasor, haritaDosyasi)

	// İlk satır tam, ikinci satır kill -9 ile yarım kalmış gibi '\n' olmadan yazılır.
	icerik := "0 1,2\n1 3,4"
	if err := os.WriteFile(yol, []byte(icerik), 0o644); err != nil {
		t.Fatalf("test dosyası yazılamadı: %v", err)
	}

	h, err := yukleHarita(klasor, 2)
	if err != nil {
		t.Fatalf("yukleHarita başarısız: %v", err)
	}
	defer h.dosya.Close()

	if !reflect.DeepEqual(h.atama[0], []uint32{1, 2}) {
		t.Errorf("shard 0 yanlış yüklendi: %v", h.atama[0])
	}
	if h.atama[1] != nil {
		t.Errorf("yarım kalan shard 1 satırı atılmalıydı, gelen: %v", h.atama[1])
	}

	// Dosya boyutunun yarım satır kesilerek 6 bayta ('0 1,2\n') indiğini doğrula.
	bilgi, err := os.Stat(yol)
	if err != nil {
		t.Fatalf("stat hatası: %v", err)
	}
	if bilgi.Size() != int64(len("0 1,2\n")) {
		t.Errorf("dosya kesilmemiş: boyut=%d, beklenen=%d", bilgi.Size(), len("0 1,2\n"))
	}
}

func TestShardHaritasiOluDugumOnceligi(t *testing.T) {
	klasor := t.TempDir()
	h, err := yukleHarita(klasor, 2)
	if err != nil {
		t.Fatalf("yukleHarita başarısız: %v", err)
	}
	defer h.dosya.Close()

	// Shard 0'ı [1, 2] düğümlerine ata.
	if _, err := h.adaylar(0, []uint32{1, 2, 3, 4}); err != nil {
		t.Fatalf("atama hatası: %v", err)
	}

	// Düğüm 2 düştüğünde, canlı sahip (1) ilk sırada gelmeli; ardından diğer canlılar.
	adaylar, err := h.adaylar(0, []uint32{1, 3, 4})
	if err != nil {
		t.Fatalf("adaylar hatası: %v", err)
	}
	if len(adaylar) != 3 || adaylar[0] != 1 {
		t.Fatalf("canlı sahip ilk sırada olmalıydı, gelen: %v", adaylar)
	}
}
