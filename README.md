# Dağıtık Vektör Deposu

**Sistem Programlama · 2026–2027**

Bir cümleyi birden fazla düğüme kaydeden, kimliğine göre geri getiren ve benzerlik sorgularında en yakın metinleri bulan bir vektör deposu.

[İş bölümü](#is) · [Kurulum](#kur) · [Mimari](#mim) · [Test sonuçları](#test) · [Ölçümler](#olc) · [Komutlar](#rehber) · [Ödev metni](odev/ODEV-METNI.md)

<a id="is"></a>
## İş bölümü

| Üye | Kod katkısı | İlgili deneyler |
|---|---|---|
| Sıla · [PR 1](https://github.com/Melike-software/vektor-deposu/pull/1) | Disk kaydı, yazma sırası, CRC denetimi ve çökme sonrası dosya kurtarma | T3 düğüm kurtarma testi, M2 |
| Melike · [PR 2](https://github.com/Melike-software/vektor-deposu/pull/2) | Bellek eşlemeli arama, eşleme büyütme, eşzamanlılık ve ölçüm aracı | T5, M1; birleşik sürümde T1–T4 ve M3 çalıştırma |
| Şeyma · [PR 3](https://github.com/Melike-software/vektor-deposu/pull/3) | Shard haritası, kopya seçimi, yedek düğüm ve dağıtık sorgu | T1 dağılımı ve T2 sorgu davranışı |
| Sude · [PR 4](https://github.com/Melike-software/vektor-deposu/pull/4) | Kalıcı katalog, açılışta kurtarma ve çökme testi betiği | T2/T3 senaryoları ve T4 katalog kurtarması |

Kod sorumluluğu ile ölçümü çalıştıran kişi farklı olabilir. T1–T4 küme kontrollerini ve M3 ölçümünü Melike kendi bilgisayarında yürüttü. T3'ün ayrıca düğüm tarafında yapılan deneyi aşağıda ayrı verilmiştir.

<a id="kur"></a>
## Kurulum ve çalıştırma

Docker Desktop veya Docker Engine ile Compose gerekir. Komutlar depo kökünde Bash ile çalıştırılır. Birleşik sürümde koordinatörün [kume.conf](kume.conf) dosyası `YERLESIM=shard` ve `KOPYA=2` kullanır. Depo türü `.env` dosyasında `DEPO=disk` olarak ayarlıdır; `DEPO=bellek` yalnızca karşılaştırma içindir ve diske yazmaz.

**Diskli test kümesi.** Boş bir test ortamında koordinatörü önce başlatın. Her düğümün farklı bir adresle kaydolduğunu kontrol etmeden veri yüklemeyin.

```bash
export DEPO=disk EMBEDDER=sahte-embedder DUGUM_SAYISI=5
grep -E '^(KOPYA|YERLESIM)=' kume.conf
docker compose up --build -d --no-deps koordinator
docker compose up --build -d --no-deps dugum
docker compose exec -T koordinator bash /kod/scripts/sor.sh STATS
```

Beş düğüm de canlı görünmeli. İlk başlatmada üyelik tamamlanana kadar birkaç saniye bekleyip `STATS` komutunu yineleyin. Boş kümede toplam sıfırdır. Deneme kayıtlarıyla masal verilerini aynı depoda karıştırmayın.

**Masal ve gerçek model.** Anlamsal arama ve cevap üretimi için boş, ayrı bir veri kümesinde `DEPO=disk EMBEDDER=model-embedder docker compose up --build -d` kullanın. Farklı embedder'larla üretilen vektörleri birlikte sorgulamayın. Masal yükleme ve ağ kurulumu için [komut rehberine](#rehber) bakın.

<a id="mim"></a>
## Mimari ve tasarım kararları

İstemci koordinatöre TCP üzerinden bağlanır. Koordinatör metni embedder sürecine boru üzerinden yollar; dönen 384 bileşenli vektörü ve metni gRPC ile depolama düğümlerine gönderir. Düğümler metni ve vektörü saklar. Koordinatör ise hangi ID'nin nerede bulunacağını kaydeder.

| İşlem | Koordinatörün görevi | Düğümün görevi |
|---|---|---|
| `ADD` | ID'yi kontrol eder, vektörü üretir, kopyaları seçer ve onayları kataloğa yazar. | Metni ve vektörü ayrı dosyalara yazar, iki eşitleme bitince onay verir. |
| `GET` | Katalogdan ilgili kopyaları bulur, birinden yanıt alamazsa diğerini dener. | ID'nin dosya konumundan metni okur ve CRC'yi doğrular. |
| `ASK` | Canlı düğümleri paralel sorgular, tekrarları eler ve ilk k sonucu seçer. | Vektörleri tarar, en iyi adayların metinlerini döndürür. |

### Shard haritası ve kopya seçimi

[Yerleşim kodu](koordinator/yerlesim.go) ID'yi SplitMix64 ile karıştırıp 64'e bölümünden kalanı alır. Doğrudan `id % 64` kullanılsaydı, örneğin yalnızca 64'ün katı olan ID'ler aynı shard'a giderdi. Karıştırma, ID dizisindeki bu düzenin tek düğüm grubuna yük bindirmesini önlemeyi amaçlar. 64 shard ile R=2 için 128 atama vardır; beş düğümde düğüm başına 25 veya 26 atama yapılabilir. Kayıtların gerçekten dengeli olup olmadığını T1'de ayrıca ölçtük.

Bir shard'ın ilk kaydında koordinatör en az shard atanmış R farklı canlı düğümü seçer. Eşitlikte küçük düğüm ID'si önce gelir. Her atama `shard_haritasi.log` dosyasına `shard düğüm1,düğüm2` biçiminde bir satır olarak eklenir ve dosya eşitlenir. Açılışta son tam satıra kadar okunur; aynı shard için son geçerli atama kullanılır. Yeni katılan düğüm henüz atanmamış shard'lar ve başarısız yazmalar için adaydır. Eski kayıtlar kendiliğinden taşınmaz.

### Yazma ve okuma akışı

- **ADD:** Koordinatör, işlemdeki ID'leri bir kilit altında tutar. Aynı ID katalogda veya işlemdeyse ikinci ADD reddedilir. Ağ çağrıları boyunca bu kilit tutulmadığından farklı ID'ler eşzamanlı ilerleyebilir. Öncelik shard'ın canlı sahiplerindedir. Yazmalar paralel yapılır; her deneme için süre sınırı 3 saniyedir. Eksik kopyalar için diğer canlı düğümler denenir. R onay toplanamazsa istemciye başarı bildirilmez.
- **GET:** Önce katalog kontrol edilir. Kayıt varsa önce canlı görünen, ardından diğer kopyalar sırayla denenir. Her denemeye 1 saniye verilir. Katalogda bulunmayan ID ile kopyalarına erişilemeyen ID farklı hatalardır.
- **ASK:** Canlı düğümler aynı anda sorgulanır. Düğüm başına süre sınırı 2 saniyedir. Koordinatör katalogda olmayan ID'leri eler, birden fazla gelen ID'yi tek kez sayar ve en iyi k sonucu seçer. Yanıt veren ve sorgulanan düğüm sayıları sonuç başlığında gösterilir.

### Katalog ve yeniden açılış

Shard haritası **yeni kaydın nereye gönderileceğini**, [katalog](koordinator/katalog.go) ise **hangi düğümlerin yazmayı onayladığını** gösterir. Örneğin bir shard'ın sahipleri 1 ve 2 iken 2 yanıt vermez, 4 yazmayı başarırsa o kayıt için katalogda 1 ve 4 yer alır. GET eski atamaya bağlı kalmaz.

`katalog.log` yalnızca sonuna eklenerek güncellenir. Sayılar little-endian biçimindedir.

| Alan | Boyut | İçerik |
|---|---:|---|
| ID | 8 bayt | Kaydın kimliği |
| Kopya sayısı | 4 bayt | Onay veren düğüm sayısı |
| Düğüm ID'leri | 4 × R bayt | Onay veren düğümler |
| IEEE CRC32 | 4 bayt | Başlık ve düğüm listesinin sağlaması |

R=2 için her kayıt 24 bayttır. Koordinatör katalog yazmalarını kilitle sıraya alır. Kaydı dosyanın sonuna ekler, `Sync` başarılı olunca bellek tablosunu günceller ve ancak bundan sonra istemciye `OK` döner. Açılışta geçerli kayıtlar baştan okunur. Yarım kayıt veya CRC uyuşmazlığı görüldüğünde günlük son geçerli konuma kadar kesilir, eşitlenir ve dosya konumu yeni sona alınır. Yalnızca bir düğümde bulunan, kataloğa girmemiş bir ID, GET ile okunamaz ve ASK sonuçlarından elenir.

Düğüm tarafındaki yazma sırası, iki dosyanın kurtarılması ve arama sırasında eşlemenin nasıl büyüdüğü aşağıdaki üye bölümlerinde açıklanmıştır.

## Görev A: Diske yazma ve kurtarma (Üye Rukiye Sıla Aslan)

**Kod:** `dugum/disk.go` · **Testler:** `dugum/disk_test.go`, `dugum/kurtarma_test.go`, `scripts/t3-dugum.sh`

### Tasarım kararları

- **Yazma sırası:** `metin.dat` → fsync → `vektor.dat` → fsync → onay. Kayıt, id → ofset
  haritasına en son eklenir; yarım kalan kayıt görünmez.
- **Idempotent:** Aynı id tekrar gelirse diske yazılmadan başarılı dönülür.
- **Kilitler:** İki `RWMutex` kullanılır. `mu`, dosyaları, kayıt konumlarını ve
  yazımı tamamlanmış kayıtların sınırlarını korur. `eslemeMu`, aramalar sürerken
  kullanılan bellek eşlemesinin kaldırılmasını önler. İki kilit birlikte
  gerektiğinde önce `eslemeMu`, sonra `mu` alınır.
- **Yazma hatası:** write ya da fsync hata verirse düğüm yeni kayıt kabul etmez; dosyalar
  yeniden açılışta kurtarılır.

### Çökmeden sonra iki dosyanın uzlaştırılması

Metin vektörden önce yazıldığı için normal bir çökmede `metin.dat` en fazla 1 kayıt ileridedir.

| Açılıştaki durum | Yapılan |
|---|---|
| Kayıt sayıları eşit | Aynen açılır |
| Metin 1 kayıt fazla (tam, yarım ya da CRC'si bozuk) | Onaylanmamıştır, `ftruncate` ile kesilir |
| Vektörün sonu yarım | Yarım kısım ve metni kesilir |
| Diğer farklar | Onaylı veri bozulmuştur; kesilmez, düğüm hata verip açılmaz |

**Sınır:** Dosya biçiminde vektör için CRC yoktur; vektör içindeki bir bozulma fark edilemez.

### Bir Kaydet'in sistem çağrıları

`strace -f -y -e trace=write,fsync` ile `TestKaydet` izlenmiştir (yollar ve veri kısaltılmıştır):

    write(4<.../metin.dat>, "\17\0\0\0\0\0\0\0\33\0\0\0\275\200)\265Prenses beyaz bi"..., 43) = 43
    fsync(4<.../metin.dat>) = 0
    write(7<.../vektor.dat>, "\17\0\0\0\0\0\0\0\7\7\7\7"..., 1544) = 1544
    fsync(7<.../vektor.dat>) = 0

Test aynı kaydı iki kez göndermektedir. Yalnızca bir kez yazılması, tekrar gelen id'nin diske
yazılmadığını (idempotent) göstermektedir.

## Üye 2 — Diskte vektör araması, T5 ve M1

**Sorumlu:** Melike Gök

**Kod:** `dugum/disk.go`, `dugum/disk_arama.go`

**Testler:** `dugum/disk_arama_test.go`, `dugum/disk_uye2_test.go`

### Arama ve eşzamanlı kayıt

Depo açılırken kurtarma tamamlandıktan sonra `vektor.dat` dosyasının
sağlam kısmı salt okunur olarak `mmap` ile belleğe eşlenir. Boş dosya
için eşleme yapılmaz. Her kayıt 8 bayt ID ve 384 adet float32 değerden
oluşur; toplam uzunluğu 1544 bayttır.

`Ara`, başlangıçta yazımı tamamlanmış kayıtların son konumunu alır.
`Kaydet` yalnızca dosyanın sonuna eklediğinden, arama mevcut kayıtları
tararken yeni kayıt yazılabilir. Arama başladıktan sonra tamamlanan
kayıtlar bir sonraki sorguda görünür.

Dosya büyümüşse ilk yeni arama daha büyük bir eşleme açar. Ayrı bir
okuma-yazma kilidi (`eslemeMu`), devam eden aramalar bitmeden eski
eşlemenin `munmap` ile kaldırılmasını önler. Depo kapanırken de önce
aramaların bitmesi beklenir, ardından eşleme kaldırılır ve dosyalar kapatılır.

Her vektörün sorguyla iç çarpımı hesaplanır. Adaylar bloklar hâlinde
elenir; eşit skorda küçük ID önce gelir. Yalnızca ilk k sonucun metni
diskten okunur. Böylece ASK 10 için bir milyon metin okumak gerekmez.



## üye 3 - Dağıtım, kopyalama ve sorgu (Şeyma GÜN)

**Kod:** `koordinator/yerlesim.go` · **Ölçüm:** `olcumler/kume/t1.txt`

### Tasarım kararları

* Yazma akışı (`Ekle`): Canlı düğüm seç → `R=2` kopyaya paralel yaz → `R` onay gelirse kataloğa işle → `OK`. Katalog güncellemesi en son yapılır; `R` onaya ulaşamayan kayıt sistemde görünür olmaz.
* Yedek deneme: Yazma sırasında bir düğüm hata verirse kalan canlı düğümlerden biri devreye alınır; `R` kopya tamamlanamazsa `YETERSIZ_KOPYA` dönülür.
* Okuma akışı (`Getir`): Kaydı tutan canlı kopyalara sırayla sorulur; ilk düğüm yanıt vermezse veya hata dönerse otomatik olarak diğer kopyaya geçilir.
* Sorgu akışı (`Sor`): Sorgu vektörü tüm canlı düğümlere `goroutine` ile paralel gönderilir. İki kopyadan dönen aynı `id` bir kez sayılır (tekilleştirilir) ve sonuçlar benzerlik skoruna göre birleştirilir.
* Zaman aşımı:  Yanıt vermeyen bir düğümün isteği kilitlememesi için tüm düğüm çağrıları `context` tabanlı zaman aşımıyla sınırlandırılır.

### Hata ve düğüm kaybı davranışları

Her kayıt `R=2` farklı düğümde tutulduğu için tek düğüm kaybında tüm kayıtlar erişilebilir kalır.

| Durum | Yapılan |
| :--- | :--- |
| Yazma sırasında 1 düğüm başarısız | Kalan canlı düğümlerden yeni hedef seçilir, `R=2` tamamlanır |
| Canlı düğümlerle `R` onay alınamaz | Katalog güncellenmez, `YETERSIZ_KOPYA` dönülür |
| `GET` sırasında ilk kopya kapalı | Diğer canlı kopyaya yönlendirilir |
| `ASK` sırasında aynı kayıt 2 düğümden döner | `id` bazlı tekilleştirme yapılır, tekrar elenir |

**Sınır:** `ADD` tek düğüme yazılıp `YETERSIZ_KOPYA` döndüğünde kısmi yazılan düğüm için geri alma (rollback) yapılmaz; istemcinin başarısız isteği aynı `id` ve aynı metinle tekrarlayacağı (idempotent retry) varsayılır.

### Yük dağılımı (T1) ve düğüm kaybı (T2)

| Metrik | Ölçülen | Hedef / Sınır |
| :--- | :---: | :---: |
| Toplam kopya | 20.000 | 20.000 (`10.000 × R=2`) |
| En yüklü / en az yüklü düğüm | 4.168 / 3.851 | 3.200 – 4.800 |
| En büyük mutlak sapma | %4,20 | ±%20 |
| T2 (1 düğüm kapalı: 10.000 `GET` + 20 `ASK`) | Geçti | Veri kaybı yok |

<img width="1121" height="808" alt="Ekran görüntüsü 2027-01-02 110536" src="https://github.com/user-attachments/assets/ca5294ea-2c41-432c-ad82-93416539088a" />


## Üye 4 — Kalıcı katalog ve çökme testleri

**Sorumlu:** Sude

**Kod:** `koordinator/katalog.go`, `scripts/cokme-testi.sh`

### Tasarım kararları (`katalog.log`)

- **Dosya biçimi:** `katalog.log` append-only binary formatta tasarlandı. Her kayıt `CRC32 (IEEE)` sağlama toplamı ve uzunluk bilgisiyle yazılır; ani kesintilerde (ör. `SIGKILL`) sonda yarım kalan kayıt açılışta ayırt edilir.
- **Çökme sonrası kurtarma:** Koordinatör yeniden açıldığında `katalog.log` baştan okunur; bozuk son kayıt `ftruncate` ile temizlenir ve bellek içi katalog ile shard haritası sağlam kayıtlardan yeniden kurulur.
- **Kalıcılık (`fsync`):** Her `ADD` işleminde `OK` yanıtı dönmeden önce kayıt diske yazılıp `fsync` çağrılır.
- **Eşzamanlılık:** Aynı `id` için eşzamanlı gelen `ADD` isteklerinden yalnızca biri kabul edilir.

### Test ve ölçüm sonuçları

- **T2:** Bir düğümün devre dışı kalması sonrasında kayıtların erişilebilirliği ve sorgu sonuçları kontrol edildi. Test geçti.
- **T3:** Kayıt yükü devam ederken bir düğüm zorla durduruldu ve yeniden başlatıldı. Çökme testi betiği başarılı sonuç verdi.
- **T4:** 5.000 kayıt eklendikten sonra koordinatör SIGKILL ile durduruldu. Yeniden başlatıldığında 5.000 kaydın tamamı doğru metinle okundu. 5001 numaralı yeni kayıt da başarıyla eklenip geri okundu.
- **M3:** İki düğümlü kümede her turda 1.000 ADD ve 100 ASK 10 isteği gönderildi. Yalnızca 1. düğüm `strace -c -f` ile izlendi. Üç turda bu düğümde ortalama 61.281,33 sistem çağrısı ölçüldü.

**Deney notu:** T1–T4 küme testleri ve M3 ölçümleri Melike tarafından kendi bilgisayarında çalıştırılmıştır.




<a id="test"></a>
## Test sonuçları

| Test | Senaryo | Gözlenen sonuç |
|---|---|---|
| T1 | 10.000 kayıt, 5 düğüm ve R=2 | 10.000 farklı ID, 20.000 kopya; beş düğüm de kabul aralığında |
| T2 | Bir düğüm kapalıyken GET ve ASK | Çökme betiği `GECTI` yazdı; kaydedilen metinler ve 20 sorgunun sıralı ID listeleri karşılaştırıldı |
| T3 | ADD sırasında düğümün durdurulup yeniden başlatılması | Birleşik küme betiği `GECTI` yazdı; bağımsız düğüm deneyi aşağıda ayrı raporlandı |
| T4 | Koordinatörün SIGKILL sonrasında aynı veriyle açılması | 5.000/5.000 metin doğru; 5001 numaralı yeni kaydın yazılması ve okunması başarılı |
| T5 | 1.000.000 vektörde tek düğüm, sıcak önbellek, ASK 10 | 295,70 / 300,17 / 285,01 ms. Ortalama 293,63 ms; tümü 2.000 ms altında |

T1–T4 için disk deposu, sahte embedder, shard yerleşimi ve iki kopya kullanıldı. T5'in farklı deney düzeni M1 ile birlikte açıklanmıştır. T6, teslim sonrası laboratuvarda en az dört fiziksel makinede T1 ve T2'nin uygulanmasıdır. Buradaki Docker sonuçları T6 değildir.

### T1 — Yük beş düğüme dengeli dağıldı mı?

Boş kümede [çökme betiğinin](scripts/cokme-testi.sh) ilk adımı 1–10.000 arasındaki ID'leri birer kez gönderdi. Bir düğüm durdurulmadan önce koordinatör günlüğündeki `STATS` çıktısı aşağıdaki gibiydi. Adres sütunu çıkarılmıştır.

```text
DUGUM 1 CANLI 4168
DUGUM 2 CANLI 4043
DUGUM 3 CANLI 4031
DUGUM 4 CANLI 3851
DUGUM 5 CANLI 3907
TOPLAM 10000
```

Katalogdaki 10.000 farklı ID ile düğümlerdeki 20.000 fiziksel kaydı ayrı saydık. Düğüm başına beklenen değer **10.000 × 2 / 5 = 4.000** kayıttır. İzin verilen ±%20 aralığı **3.200–4.800** kayıttır.

| Düğüm | Kopya | Ortalamadan fark | Sapma |
|---|---:|---:|---:|
| 1 | 4.168 | +168 | +%4,20 |
| 2 | 4.043 | +43 | +%1,08 |
| 3 | 4.031 | +31 | +%0,78 |
| 4 | 3.851 | −149 | −%3,73 |
| 5 | 3.907 | −93 | −%2,33 |
| **Toplam** | **20.000** | **0** | |

En büyük mutlak sapma %4,20'dir. Beş düğüm de sınırlar içindedir.

**Bağımsız T1 doğrulaması:** `python3 scripts/teslim_kontrol.py t1` komutunu
ayrı ve boş bir kümede çalıştırdık. 10.000 ADD isteğinin tamamı `OK` döndürdü.
Yukarıdaki düğüm dağılımını bu çalıştırmada da elde ettik.
[T1 test çıktısı](olcumler/kume/t1.txt)

### T2 ve T3 — Düğüm kaybı ve geri dönüşü

[Çökme betiği](scripts/cokme-testi.sh) aynı kümede iki senaryoyu sırayla uygular. Deneyde 3. düğüm kullanıldı. Aşağıdaki komut **yalnızca ayrı, boş bir test kümesinde** çalıştırılmalıdır. Betik düğümü zorla durdurur, mevcut kayıtlara veri ekler ve 7000 portunu kullanır.

```bash
# Yalnızca boş bir test projesinde: 3 numaralı düğümün adı Compose projesine bağlıdır.
KONT_DUGUM="$(docker compose ps -q dugum | while read -r id; do docker inspect -f '{{.Name}}' "$id"; done | grep -E -- '-dugum-3$')"
test -n "$KONT_DUGUM" && KONT_DUGUM="${KONT_DUGUM#/}" bash scripts/cokme-testi.sh
```

**T2.** Betik, ilk yüklemede OK yanıtı alan ID'leri saklar. Düğüm kapanmadan önce 20 sabit sorgunun ilk 10 ID'sini kaydeder. Düğümü SIGKILL ile durdurur, üyelik bilgisinin güncellenmesi için bekler. GET ile metinleri kontrol eder; aynı sorguların sonuçlarını ilk turla sıra dahil karşılaştırır.

**T3.** Düğüm geri döndükten sonra betik 2.000 ADD isteği içeren ikinci bir yük başlatır. Üçüncü düğümü durdurup yeniden başlatır. Kaydettiği OK yanıtlarının metinlerini GET ile doğrular. Bu çalışmanın sonunda beş düğüm canlı, katalogda 12.000 farklı kayıt vardı.

```text
T2 (1 düğüm kill -9, 10000 GET + 20 ASK):  GECTI
T3 (yük altında kill -9 ve yeniden başlatma):  GECTI
```

Bu iki satır betiğin çıktısıdır. T2 karşılaştırması aynı kümedeki önceki ve sonraki sonuçlara dayanır; dışarıdan bir referans listesi kullanılmadı. T3'te bu betik sabit bir düğüm ve sabit bekleme süresi kullanır. Rastgele düğüm seçen ve öldürme sırasında yükün sürdüğünü ayrıca kontrol eden [ikinci T3 betiğinin](scripts/t3-dugum.sh) sonucu da aşağıda verilmiştir.

### T3 (düğüm tarafı)

`bash scripts/t3-dugum.sh`: yük sürerken rastgele bir düğüm `kill -9` ile öldürülüp yeniden başlatılır.

    kill -9: vektor-deposu-dugum-4
    gönderilen: 3000   OK: 2951   OK almayan: 49
    T3 (düğüm tarafı): GECTI

Bu deney, birleştirmeden önce `YERLESIM=basit` ve tek kopya ile yapılmıştır.

### T4 ve M3 için ortak ortam

**T4/M3 ortamı:** 13th Gen Intel(R) Core(TM) i7-13620H · Linux-6.18.58.1-microsoft-standard-WSL2-x86_64-with-glibc2.39 | Docker version 29.10.2, build 57d3ebd | Docker Compose version v5.8.1. Fiziksel disk: CT1000E100SSD8, 1 TB NVMe SSD. Windows üzerinde WSL2 ve Docker Desktop kullanıldı.

**Testleri çalıştıran:** Melike. İki deneyde de disk deposu, shard yerleşimi, iki kopya ve sahte embedder kullanıldı. Test aracı her deney için boş bir Docker Compose projesi başlattı. Proje kökünden, test aracının bulunduğu dizine göre yolu ayarlayarak çalıştırılan komut:

```bash
python3 scripts/teslim_kontrol.py
```

Araç, çalıştırıldığı sırada yerel `origin/main` referansının gösterdiği sürümü geçici bir dizine çıkardı. Ölçülen kod sürümü: `e9b9a06`. Komut, [deney aracı](scripts/teslim_kontrol.py) depo içine alındıktan sonraki göreli yoluyla gösterilmiştir. Varsayılan çalıştırma T4 ve M3 deneylerini yapar.

### T4 — Koordinatör aniden kapanırsa kayıtlar geri geliyor mu?

Beş düğümlü kümede 5.000 farklı kayıt için ADD yanıtlarının tamamı OK olduktan sonra yalnızca koordinatör SIGKILL ile durduruldu. Depolama düğümleri çalışmaya devam etti. Koordinatör aynı veri birimiyle yeniden başlatıldı.

```text
DUGUM 1 172.20.0.3:7100 CANLI 2084
DUGUM 2 172.20.0.4:7100 CANLI 1982
DUGUM 3 172.20.0.5:7100 CANLI 1958
DUGUM 4 172.20.0.6:7100 CANLI 1947
DUGUM 5 172.20.0.7:7100 CANLI 2029
TOPLAM 5000
T4 GECTI: 5000/5000 ADD OK → koordinatör SIGKILL → yeniden başlatma → 5000/5000 GET doğru metin; ADD 5001 ve GET 5001 başarılı.
```

**Sonuç: Geçti.** Düğümlerdeki kayıt sayılarının toplamı 10.000, farklı kayıt sayısı 5.000'dir. Bu sayılar iki kopyalı yerleşimle tutarlıdır. Doğrulama yalnızca sayım üzerinden yapılmadı: her ID için GET yanıtındaki metin, yüklenen metinle karşılaştırıldı. 5001 numaralı yeni kayıt da yazılıp geri okundu. Bu test, koordinatör sürecinin çökmesini sınar; bütün makinelerin aynı anda güç kaybetmesini sınamaz.

<a id="olc"></a>
## Ölçüm sonuçları

| Deney | Üç tekrarın ortalaması | Ne ölçüldü? |
|---|---|---|
| M1 | Sıcak mmap 293,63 ms; read 457,43 ms | Tek düğümde bir milyon vektör için istemcide ASK 10 süresi |
| M2 | fsync açık 93,1; kapalı 5.748,2 ADD/sn | Kalıcılık için yapılan iki eşitlemenin yazma hızına etkisi |
| M3 | 61.281,33 çağrı/tur | Bir düğümde 1.000 kayıt ve 100 arama sırasında sistem çağrıları |

M1, M2 ve M3 farklı iş yüklerini ölçer. M2'nin hızları ile M3'ün çağrı sayıları doğrudan karşılaştırılamaz. M1 ve M3 için kullanılan fiziksel disk **CT1000E100SSD8, 1 TB NVMe SSD** idi. M1 doğrudan WSL2 üzerinde, M3 Docker Desktop ile çalıştırıldı. M2'nin makinesi kendi bölümünde belirtilmiştir.

### T5 ve M1 — Deney düzeni

- İşlemci: 13th Gen Intel Core i7-13620H
- Ortam: Ubuntu 24.04, WSL2, ext4, `/dev/sdd` sanal disk; Docker kullanılmadı.
- Veri: 1.000.000 kayıt, tek disk düğümü, sahte embedder, ASK 10.
- Yükleme: Ölçüm aracı geçici depoda veri dosyalarını toplu üretir.
  Ölçüm derlemesinde basit yerleşimin kataloğu üretilen ID'lerle doldurulur.
  Bu deney ADD dayanıklılığını veya kalıcı shard kataloğunu sınamaz.
- Karşılaştırma: Geçici Go derlemelerinde aynı arama ve sıralama kodu
  kullanılır. `read` sürümü her sorguda vektör dosyasını önceden ayrılmış
  tampona bütünüyle okur. `mmap` sürümü eşlenmiş alanı tarar.
- Her yöntem ve önbellek durumu için üç tekrar yapıldı. Sorgudan önce
  vektör dosyasının bellekteki sayfa oranı soğukta %0, sıcakta %100
  olarak doğrulandı. Bu kontrol WSL içindeki dosya önbelleğine aittir.
- ASK süresi TCP istemcisinde sorgunun gönderilmesinden 10. sonucun
  okunmasına kadar ölçüldü. Ara süresi ve `getrusage` ile alınan
  minor/major page fault farkları yalnızca düğümdeki Ara çağrısına aittir.

Proje kökünde çalıştırılan komutlar:

`go test -race -count=1 -v ./dugum`

`python3 scripts/uye2_olcum.py --n 1000000 --tekrar 3`

### Ölçüm sonuçları

| Yöntem | Önbellek | Ort. ASK (ms) | Ort. Ara (ms) | Ort. minor | Ort. major |
|---|---|---:|---:|---:|---:|
| mmap | Sıcak | 293,63 | 292,88 | 0,0 | 0,0 |
| read | Sıcak | 457,43 | 456,63 | 0,3 | 0,0 |
| mmap | Soğuk | 600,54 | 599,68 | 1.143,7 | 1,0 |
| read | Soğuk | 660,21 | 659,36 | 0,3 | 0,0 |

**T5:** Sıcak önbellekte mmap ile ASK 10 süreleri 295,70 ms, 300,17 ms
ve 285,01 ms oldu. Üçü de 2.000 ms sınırının altında kaldı. İki yöntem
de bütün turlarda aynı 10 sonucu aynı sırada döndürdü.

**M1 yorumu:** Sıcak önbellekte mmap ile ortalama ASK süresi read'e
göre %35,8 daha kısaydı. mmap, hazır sayfalara eşleme üzerinden erişirken
read her sorguda dosyanın tamamını kullanıcı alanındaki tampona kopyaladı.
Soğukta ortalama fark %9,0'a düştü. İlk soğuk turda read, diğer iki turda
mmap daha hızlıydı; dolayısıyla soğukta her turda aynı yöntem kazanmadı.

Soğuk mmap taramasında ortalama 1.143,7 minor ve 1 major fault görüldü.
Bir page fault bir disk okumasına karşılık gelmez. Çekirdek bir erişimde
birden fazla sayfayı önceden okuyabilir. read sürümünde diskten veri alınsa
bile önceden ayrılmış tampona yapılan okuma, süreçte major fault oluşturmak
zorunda değildir. Bu nedenle major=0, disk G/Ç yapılmadığını kanıtlamaz.

[Ham ölçümler](olcumler/uye2/olcum.csv) · [Özet](olcumler/uye2/ozet.txt) · [İlk 10 sonuç](olcumler/uye2/ilk10.txt) · [Makine bilgileri](olcumler/uye2/ortam.txt)

### M2: fsync'in maliyeti

**Komut:** `yuk ekle -n 5000 -es 8` (5 düğüm, `DEPO=disk`, `sahte-embedder`, `YERLESIM=basit`, tek kopya)
**Makine:** Intel Core i5-12450H, Samsung NVMe SSD, Windows 11 + WSL2, Docker Desktop 29.10.2 (12 CPU, ~7,6 GB bellek)

| | 1. tur | 2. tur | 3. tur | Ortalama | Ort. gecikme |
|---|---|---|---|---|---|
| fsync açık (ADD/sn) | 87,9 | 103,2 | 88,3 | **93,1** | 86,2 ms |
| fsync kapalı (ADD/sn) | 5958,4 | 6147,3 | 5138,9 | **5748,2** | 1,4 ms |

**Yorum:** fsync yazmayı yaklaşık 62 kat yavaşlatmaktadır. fsync yokken `write` veriyi sayfa
önbelleğine bırakıp döner; fsync varken her kayıt diske inmeyi iki kez bekler. Ayrıca beş düğüm
aynı fiziksel diski paylaşmaktadır. fsync'siz sürüm kabul edilemez: elektrik kesilirse ya da
işletim sistemi çökerse OK verilmiş kayıtlar kaybolabilir. `kill -9` testi bunu göstermez,
çünkü process ölse de çekirdeğin önbelleği yaşar.

### M3 — Bir düğümde 1.000 kayıt ve 100 arama

Her turda iki canlı düğüm ve iki kopya kullanıldı. Böylece her yazma her iki düğüme de yönlendirildi. Her turda önce 1.000 ADD, ardından 100 ASK 10 gönderildi. Tüm ADD'ler OK döndü. Her aramada iki düğümden de yanıt geldi (2/2); istemci 10 farklı, geçerli ID aldığını doğruladı. Yalnızca **1. düğüm** `strace -c -f` ile izlendi. Aşağıdaki sayılar kümenin tamamına değil, tek düğüme aittir.

Test aracının her turda oluşturduğu 1.000 ADD, 100 ASK 10 ve QUIT içeren girdi dosyası için çalıştırdığı komut:

```bash
bash scripts/strace-dugum.sh 1 sh -ec 'nc -N 127.0.0.1 7000 < /kod/m3-girdi.txt'
```

| Sistem çağrısı | 1. tur | 2. tur | 3. tur | Ortalama |
|---|---:|---:|---:|---:|
| `fsync` | 2.000 | 2.000 | 2.000 | 2.000,00 |
| `futex` | 13.073 | 13.439 | 13.380 | 13.297,33 |
| `mmap` | 23 | 30 | 25 | 26,00 |
| `munmap` | 2 | 2 | 2 | 2,00 |
| `pread64` | 2.005 | 2.005 | 2.005 | 2.005,00 |
| `read` | 6.511 | 6.519 | 6.518 | 6.516,00 |
| `write` | 5.220 | 5.222 | 5.220 | 5.220,67 |
| **Tüm çağrılar** | 60.094 | 62.427 | 61.323 | 61.281,33 |

Tablo seçilmiş çağrıları gösterir. [Tüm çağrılar ve ortalamalar](olcumler/kume/m3-ortalama.csv) · [strace 1](olcumler/kume/m3-1-strace.txt) · [strace 2](olcumler/kume/m3-2-strace.txt) · [strace 3](olcumler/kume/m3-3-strace.txt). Son satır, listelenmeyen çağrılar dahil strace toplamıdır. Değerler süre değil, çağrı sayısıdır.

**Sonuçların yorumu**

- **fsync:** Düğüm her yeni kayıt için önce metin dosyasında, ardından vektör dosyasında `fsync` çağırır. 1.000 kayıt × 2 dosya = 2.000 çağrı beklenir. Her üç turda da tam bu sayı ölçüldü. İkinci düğüm ve koordinatör bu sayıya dahil değildir.
- **pread64:** Vektör taraması eşlenmiş alandan yapılır. İlk on metin okunurken her sonuç için başlık ve içerik ayrı ReadAt işlemleri gerektirir. Bu, 100 × 10 × 2 = 2.000 okuma demektir. Her turda bunun beş üzerinde çağrı görüldü. Toplu özet, ek beş çağrının hangi dosyadan geldiğini göstermez.
- **mmap ve munmap:** Dosyaya her kayıt eklendiğinde yeniden eşleme yapılmaz. Arama daha geniş bir alan gerektirdiğinde eşleme büyütülür. strace özeti Go çalışma zamanının eşlemelerini de içerir. Bu nedenle 26 mmap, vektör dosyasının 26 kez eşlendiği anlamına gelmez.
- **read ve write:** Sayılar yalnızca veri dosyalarına erişimi değil, düğümün ağ iletişimi gibi işlemlerini de içerir. Bir istemci komutu birden fazla sistem çağrısı üretebilir.
- **futex:** İş parçacıklarının bekletilmesi ve uyandırılması için kullanılır. Aynı iş yükünde bile zamanlama değişebildiğinden çağrı sayısı turlar arasında farklılık gösterebilir.

<a id="rehber"></a>
## Komut rehberi ve dosya dizini

| Bileşen | Dosya | Durum |
|---|---|---|
| Küme üyeliği: katılım, kalp atışı, CANLI/OLU | `koordinator/kume.go`, `dugum/uyelik.go` | hazır |
| gRPC arayüzü ve üretilmiş kodu | `proto/kume.proto`, `kumepb/` | hazır |
| Düğümler arası mesaj (Selam) | `dugum/sunucu.go`, `dugum/uyelik.go` | hazır |
| İstemci protokolü (ADD, GET, ASK, ANSWER, STATS, QUIT) | `koordinator/protokol.go`, `koordinator/sunucu.go` | hazır |
| Embedding modeli (çocuk process, pipe) | `koordinator/embedder.go`, `cmd/sahte-embedder` | hazır |
| Dil modeli ile cevap üretme | `koordinator/uretici.go` | hazır |
| Tek komutla çalıştırma | `docker-compose.yml`, `Dockerfile`, `.env` | hazır |
| Ölçüm ve test araçları (`yuk`, `onbellek`, `strace-dugum.sh`) | `cmd/yuk`, `cmd/onbellek`, `scripts/strace-dugum.sh` | hazır |
| **Görev A:** sistem çağrılarıyla diske yazma | `dugum/disk.go` | uygulandı |
| **Görev B:** shard koordinasyonu, katalog | `koordinator/yerlesim.go`, `koordinator/katalog.go` | uygulandı |
| Çökme testi scripti | `scripts/cokme-testi.sh` | uygulandı |
| Karşılaştırma için alternatifler | `dugum/bellek.go`, `koordinator/basit_yerlesim.go` | alternatif deney modu |

## 1. Gereksinimler

- Docker Desktop (Windows, macOS) ya da Docker Engine (Linux)
- `go-baslangic` reposundaki ortam. İmajlar ilk çalıştırmada kendiliğinden
  indirilmektedir (toplam ~2,5 GB, bir kez).
- Docker Desktop'ta en az 4 GB bellek ayrılmış olmalıdır (Settings → Resources).

## 2. Varsayılan modelle başlatma

Repo klasöründe:

```bash
docker compose up --build
```

1 koordinatör (gerçek embedding modeliyle), 5 depolama düğümü ve dil modeli
başlamaktadır. Düğümler kendiliğinden kümeye katılmakta ve birbirlerine selam
göndermektedir. Durdurmak için Ctrl+C'ye basınız.

Arka planda çalıştırmak ve günlükleri izlemek için:

```bash
docker compose up --build -d
docker compose logs -f koordinator
docker compose logs -f dugum
```

## 3. Masalınızı yükleme ve soru sorma

Grubunuza verilen `grup-NN.txt` dosyasını `veri/` klasörüne kopyalayınız. Sonra:

```bash
docker compose exec koordinator bash /kod/scripts/yukle.sh /kod/veri/grup-NN.txt
docker compose exec koordinator bash /kod/scripts/sor.sh "ASK 3 Kahramanın atının adı neydi?"
docker compose exec koordinator bash /kod/scripts/sor.sh "ANSWER 5 Kahramanın atının adı neydi?"
docker compose exec koordinator bash /kod/scripts/sor.sh STATS
```

Masalınız gelene kadar `veri/ornek-masal.txt` dosyası kullanılabilir; örnek
sorular ve beklenen cevaplar `veri/ornek-sorular.txt` dosyasındadır.
Bütün soruları tek seferde sormak ve beklenen cevabın bulunup bulunmadığını görmek için:

```bash
docker compose exec koordinator yuk soru-testi /kod/veri/ornek-sorular.txt          # yalnızca ASK
docker compose exec koordinator yuk soru-testi -answer /kod/veri/ornek-sorular.txt  # ANSWER da (yavaş)
```

Hazır `BellekDepo` ile 25 sorunun 21'inde doğru cümle ilk 5 sonuç içinde gelmektedir. Kendi
kodunuzla da aynı sonuç alınmalıdır. Kendi masalınız için aynı biçimde (`soru<TAB>beklenen`)
bir soru dosyası yazabilirsiniz.

Komutları elle yazmak için koordinatöre bağlanınız:

```bash
docker compose exec koordinator nc localhost 7000
```

Embedding modelinin metinleri nasıl sayılara çevirdiğini kümeden bağımsız görmek için:

```bash
docker compose exec koordinator vektorle /kod/veri/ornek-masal.txt
docker compose exec koordinator vektorle -sor "Değerli eşyayı kim çaldı?" /kod/veri/ornek-masal.txt
```

## 4. Kümeyle oynama

| Amaç | Komut |
|---|---|
| Düğüm sayısını 8 yapmak | `docker compose up -d --scale dugum=8` |
| 3. düğümü `kill -9` ile öldürmek | `docker kill -s KILL vektor-deposu-dugum-3` |
| 3. düğümü yeniden başlatmak | `docker start vektor-deposu-dugum-3` |
| Koordinatörü öldürmek | `docker kill -s KILL vektor-deposu-koordinator-1` |
| Embedder'ı öldürmek | `docker compose exec koordinator pkill -9 -f model-embedder` |
| 3. düğümün sistem çağrılarını izlemek | `docker compose exec --index 3 dugum sh -c 'strace -f -p $(pidof dugum)'` |
| 3. düğümün veri klasörüne bakmak | `docker compose exec --index 3 dugum ls -l /veri/dugum-3` |
| Kümeyi durdurmak (veriler kalır) | `docker compose down` |
| Kümeyi verileriyle birlikte silmek | `docker compose down -v` (kalıcı verileri de siler) |

### 4.1 Ölçüm araçları

Ölçümler (ödev metni, bölüm 8) için şu araçlar hazır verilmektedir. Yük ölçümlerinde
`.env` dosyasında `EMBEDDER=sahte-embedder` kullanınız; gerçek model cümle başına 30–100 ms
harcadığı için sizin kodunuzun süresini gölgelemektedir.

| Amaç | Komut | Ölçüm |
|---|---|---|
| 10.000 ADD gönderip saniyedeki ADD sayısını ve gecikmeyi ölçmek | `docker compose exec koordinator yuk ekle -n 10000 -es 8` | M2 |
| 100 ASK gönderip gecikme dağılımını ölçmek | `docker compose exec koordinator yuk sor -n 100 -k 10` | M1, M4 |
| Bir düğümün sistem çağrılarını bir komut süresince saymak | `bash scripts/strace-dugum.sh 1 yuk ekle -n 1000 -es 1` | M3 |
| Bir dosyanın yüzde kaçının sayfa önbelleğinde olduğunu görmek | `docker compose exec --index 1 dugum onbellek durum /veri/dugum-1/vektor.dat` | M1, M5 |
| Bir dosyayı önbellekten atmak (soğuk önbellek; root gerekmez) | `docker compose exec --index 1 dugum onbellek bosalt /veri/dugum-1/vektor.dat` | M1, M5 |
| Bir komutun süresini, CPU zamanını ve page fault sayılarını görmek | `/usr/bin/time -v <komut>` | M1, M5 |

- `yuk ekle` her seferinde aynı cümleleri üretmektedir (`-tohum`); id'ler `-ilk` ile verilmektedir. Aynı id ikinci kez gönderilirse `ERROR VAR` alınmaktadır.
- `yuk` bilgisayarınızdan da çalıştırılabilmektedir: `go run ./cmd/yuk -adres 127.0.0.1:7000 sor -n 100`.
- `onbellek bosalt`, `posix_fadvise(POSIX_FADV_DONTNEED)` ile yalnızca verilen dosyanın sayfalarını atmaktadır; `echo 3 > /proc/sys/vm/drop_caches` gibi bütün sistemi etkilememekte ve Docker Desktop'ta da çalışmaktadır. Ardından `onbellek durum` ile %0'a indiği doğrulanmalıdır.
- `strace-dugum.sh` çıktısı `strace-dugum-<no>.txt` dosyasına da yazılmaktadır. R=2 ve 5 düğümde her kayıt yalnızca 2 düğüme gittiği için seçilen düğüm isteklerin bir kısmını görmektedir.

## 5. Ayarlar

`.env` (docker compose kendiliğinden okumaktadır):

| Değişken | Değerler |
|---|---|
| `DUGUM_SAYISI` | düğüm sayısı (varsayılan 5) |
| `DEPO` | `bellek` (hazır) · `disk` (Görev A) |
| `EMBEDDER` | `model-embedder` (gerçek model) · `sahte-embedder` (testler, hızlı ve deterministik) |

`kume.conf` (koordinatör):

| Değişken | Değerler |
|---|---|
| `KOPYA` | her kaydın kaç düğümde saklanacağı, R (varsayılan 2) |
| `YERLESIM` | `basit` (hazır) · `shard` (Görev B) |

Ayar değiştirildikten sonra `docker compose up --build -d` komutunu tekrar çalıştırınız.

## 6. Geliştirme döngüsü

Kodu değiştirdikten sonra yalnızca şu komut yeterlidir; değişen imajlar yeniden
derlenmekte ve değişen konteynerler yeniden başlatılmaktadır:

```bash
docker compose up --build -d
```

Docker Compose olmadan, process'ler hâlinde (strace ve `kill -9` denemeleri için
en kolay yol) `go-baslangic` ortamının içinde:

```bash
bash scripts/yerel-kume.sh 3 disk        # 1 koordinatör + 3 düğüm, sahte-embedder ile
kill -9 $(cat veri/log/dugum-2.pid)
strace -f -e trace=write,fsync -p $(cat veri/log/dugum-1.pid)
bash scripts/yerel-kume.sh durdur
```

## 7. Grupta çok makineli çalıştırma

Dört kişilik ekipte T6 için A makinesinde dil modeli, B makinesinde koordinatör ve iki düğüm, C makinesinde iki düğüm ve D makinesinde bir düğüm çalıştırılması planlanır. Her depolama makinesinde disk deposu seçilir. Üyelik ve beş ayrı düğüm adresi doğrulandıktan sonra T1 ve T2 çalıştırılır. Tek bilgisayardaki beş konteyner bu deneyi karşılamaz.

Gruplar 3–4 kişiden oluşmaktadır; sistem en az iki makinede çalıştırılmaktadır.
Makineler iki türe ayrılmaktadır:

| Makine | Sayı | Çalışan | Script |
|---|---|---|---|
| Dil modeli makinesi | 1 | llama.cpp sunucusu (port 8081) | `scripts/dil-modeli.sh` |
| Küme makineleri | en az 1 | koordinatör (yalnızca birinde, port 7000/7001) ve düğümler (port 7101–7109) | `scripts/kume-makinesi.sh` |

**Her grup dil modelini kendi bilgisayarlarından birinde çalıştırmaktadır;** bölüm
tarafından ortak bir dil modeli sunucusu verilmemektedir. Ekran kartı
gerekmemektedir: Qwen3.5-4B (`orta`) yalnızca işlemciyle de çalışmaktadır (dizüstü
bir işlemcide bir cevap yaklaşık 10–30 saniye). **Dil modeli makinesi olarak belleği
en fazla olan (en az 8 GB) bilgisayarı seçiniz.** Grupta NVIDIA ekran kartlı bir
bilgisayar varsa o seçilip 9B modeli (`buyuk --gpu`) kullanılabilmektedir. Grup
sayısına göre dağılım şöyledir:

| Grup | Dil modeli makinesi | Küme makineleri |
|---|---|---|
| 3 kişi | A | B: koordinatör ve düğümler; C: düğümler |
| 4 kişi | A | B: koordinatör ve düğümler; C ve D: düğümler |

Dil modeli makinesi de isterse düğüm çalıştırabilmektedir (düğümler az bellek
kullanmaktadır). Bütün makineler aynı ağda olmalı ve güvenlik duvarı ilgili
portlara izin vermelidir.

### 7.1 Dil modeli makinesi

```bash
bash scripts/dil-modeli.sh kucuk         # Qwen3.5-0.8B, indirme yok, ~1,5 GB RAM
bash scripts/dil-modeli.sh orta          # Qwen3.5-4B, ~3 GB bir kez indirilir, ~4 GB RAM (önerilen)
bash scripts/dil-modeli.sh buyuk --gpu   # Qwen3.5-9B, ~5,7 GB, NVIDIA ekran kartıyla
```

Script modeli indirmekte (SHA-256 ile doğrulamaktadır), sunucuyu başlatmakta,
bir deneme sorusu göndermekte ve koordinatör makinesinde çalıştırılacak komutu
basmaktadır. Sunucu arka planda çalışmaya devam etmektedir:

```bash
bash scripts/dil-modeli.sh dene          # bir soru gönderip süresini ölçer
docker logs -f vektor-dil-modeli         # günlükler
bash scripts/dil-modeli.sh durdur
```

### 7.2 Küme makineleri

Koordinatör makinesinde (dil modeli 10.0.0.7'de çalışıyorsa):

```bash
bash scripts/kume-makinesi.sh koordinator 10.0.0.7
```

Her düğüm **ayrı bir terminalde** başlatılmaktadır; koordinatör makinesi de
düğüm çalıştırabilmektedir. Koordinatörün IP'si 10.0.0.5 ise:

```bash
bash scripts/kume-makinesi.sh dugum 10.0.0.5 1     # 1. terminal
bash scripts/kume-makinesi.sh dugum 10.0.0.5 2     # 2. terminal
```

Düğümün adı makinenin IP'sinin son sayısından ve düğüm numarasından
oluşmaktadır: 10.0.0.12 makinesindeki 2. düğüm `dugum-122` adını almakta ve
7102 portunu dinlemektedir. Aynı komut tekrar çalıştırıldığında düğüm aynı
kimlikle ve aynı veri klasörüyle kümeye geri dönmektedir.

| Amaç | Komut |
|---|---|
| Düğümü `kill -9` ile öldürmek | `docker kill -s KILL dugum-122` |
| Düğümü düzgünce durdurmak | düğümün terminalinde Ctrl+C |
| Düğümün sistem çağrılarını izlemek | `docker exec dugum-122 sh -c 'strace -f -p $(pidof dugum)'` |
| Bu makinedeki kümeyi durdurmak | `bash scripts/kume-makinesi.sh durdur` |

Depo türü `.env` dosyasındaki `DEPO` değişkeninden alınmaktadır. IP
kendiliğinden bulunamazsa (Windows/WSL'de) `ipconfig` ile bakılan adres
verilmelidir:

```bash
IP=10.0.0.12 bash scripts/kume-makinesi.sh dugum 10.0.0.5 1
```

Tek başına geliştirme yaparken (dil modeli makinesine erişim yokken) koordinatör
`yok` ile başlatılabilmektedir; o durumda ANSWER dışındaki bütün komutlar
çalışmaktadır:

```bash
bash scripts/kume-makinesi.sh koordinator yok
```

## 8. gRPC kodunun yeniden üretilmesi

`proto/kume.proto` değiştirilirse `kumepb/` yeniden üretilmelidir. `protoc`,
`protoc-gen-go` ve `protoc-gen-go-grpc` kurulu bir ortamda:

```bash
protoc --go_out=. --go_opt=module=vektordeposu --go-grpc_out=. --go-grpc_opt=module=vektordeposu proto/kume.proto
```

Değişikliğin gerekçesi README'nize yazılmalıdır.
