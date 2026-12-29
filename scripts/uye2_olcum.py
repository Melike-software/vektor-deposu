#!/usr/bin/env python3
"""Üye 2 — WSL2/Linux, tek düğüm: gerçek TCP ASK 10 ve read/mmap karşılaştırması.
Proje kökünde: python3 scripts/uye2_olcum.py --n 10000 --tekrar 1   # küçük kontrol
                python3 scripts/uye2_olcum.py --n 1000000
İlk çalıştırma Go paketlerini indirebilir. Kalıcı veriye ve kaynak koda yazmaz.
T5 için yalnızca yükleme biçimi serbesttir: burada sıralı ID'leri ve iki dosyayı
önceden üretiyoruz. Bu bir ADD dayanıklılık veya shard katalog testi değildir.
"""
import argparse, binascii, csv, json, os, platform, re, shutil, socket, statistics
import struct, subprocess as sp, sys, tempfile, time
from contextlib import contextmanager
from pathlib import Path

ROOT = Path.cwd()
SORU = "Kayıp anahtarı kim buldu"
BAYT = 384 * 4
KAYIT = BAYT + 8
K = 10

# Yalnızca ölçüm ikilisinde, düğümün Ara çağrısı boyunca RUSAGE_SELF farkı.
# TCP süresi ayrıca istemcide, gönderimden 10. satırın okunmasına dek tutulur.
SAYAC = r'''
package dugum

import (
    "fmt"
    "io"
    "os"
    "syscall"
    "time"
)

// Yalnızca ilk, ölçüme alınmayan ısınmadan sonra mmap sayfa tablolarını bırak.
// Dosya önbelleğini atan onbellek bosalt daha sonra dışarıdan çalışır.
var uye2Isindi bool
func uye2Hazirlik(alan []byte) {
    if !uye2Isindi {
        uye2Isindi = true
        if err := syscall.Madvise(alan,syscall.MADV_DONTNEED); err != nil {panic(err)}
    }
}

func uye2Basla() func() {
    var once syscall.Rusage
    if err := syscall.Getrusage(syscall.RUSAGE_SELF, &once); err != nil { panic(err) }
    t := time.Now()
    return func() {
        sure := time.Since(t)
        var son syscall.Rusage
        if err := syscall.Getrusage(syscall.RUSAGE_SELF, &son); err != nil { panic(err) }
        fmt.Fprintf(os.Stderr, "UYE2_OLCUM %d %d %d\n", sure.Nanoseconds(), son.Minflt-once.Minflt, son.Majflt-once.Majflt)
    }
}

// Read derlemesinde mmap adresi yerine düğüm başına tek bir []byte tampon.
// İlk tam okuma, tamponu da ısıtır. Bu sürüm tek istemcili, salt okuma deneyidir.
func uye2Tampon(_ *os.File, uzunluk int64) ([]byte,error) {
    return make([]byte, uzunluk), nil
}
func uye2Birak(_ []byte) error { return nil }

func uye2Oku(f *os.File, b []byte) error {
    if _, err := f.Seek(0,io.SeekStart); err != nil {return err}
    _,err := io.ReadFull(f,b)
    return err
}
'''

def derle(gecici, ad, hedef, degisim=None):
    komut = ["go", "build", "-buildvcs=false", "-mod=readonly"]
    if degisim:
        # Kaynaklar depoda değişmez. Go derleyicisine geçici karşılıklarını ver.
        dizi = {}
        for i, (yol, icerik) in enumerate(degisim.items()):
            yeni = gecici / (ad + str(i) + ".go")
            yeni.write_text(icerik)
            dizi[str(ROOT/yol)] = str(yeni)
        harita = gecici / (ad+".json")
        harita.write_text(json.dumps({"Replace": dizi}))
        komut.append("-overlay="+str(harita))
    sp.run(komut+["-o", str(gecici/ad), "./cmd/"+hedef], check=True)

def hazirla(tmp, n):
    print("Derleme: sahte-embedder, onbellek, koordinatör ve iki düğüm sürümü...", flush=True)
    for ad in ("sahte-embedder", "onbellek"):
        derle(tmp, ad, ad)

    # BasitYerlesim bellekte katalog tutar. Tamamı oluşturulan 1..n ID'lerini
    # tek düğüme bağla. Sorgu, gRPC ve sonuçları filtreleme kodu değişmez.
    yol = "koordinator/basit_yerlesim.go"
    kaynak = (ROOT/yol).read_text()
    m = re.search(r'func YeniBasitYerlesim\([^{]+\{\s*return\s+(&BasitYerlesim\{[^\n]+\})\s*\}', kaynak)
    alan = re.search(r'(\w+)\s+map\[uint64\]uint32', kaynak)
    if not m or not alan:
        raise ValueError("BasitYerlesim şablonu farklı; ölçüm için sürümü kontrol et.")
    kur = ('y := ' + m[1] + '\n\tfor id := uint64(1); id <= ' + str(n) +
           '; id++ { y.' + alan[1] + '[id] = 1 }\n\treturn y\n}')
    s = kaynak[:m.start()] + kaynak[m.start():m.end()].split('{',1)[0] + '{\n\t' + kur + kaynak[m.end():]
    derle(tmp, "koordinator", "koordinator", {yol:s})

    yol = "dugum/disk.go"
    disk = (ROOT/yol).read_text()
    imza = re.search(r'func \(d \*DiskDepo\) Ara\([^{]+\{', disk)
    alan = re.search(r'd\.esleme\[:(\w+)\]',disk)
    if not imza or not alan or "d.vektorDosya" not in disk:
        raise ValueError("Önce üye 2'nin mmap sürümünü kontrol et: dugum/disk.go")
    for mod in ("mmap", "read"):
        govde = "\n\tdefer uye2Basla()()\n"
        if mod=="mmap":
            govde = "\n\tdefer uye2Hazirlik(d.esleme)\n"+govde
        s = disk[:imza.end()] + govde + disk[imza.end():]
        if mod == "read":
            # Aynı tarama, aynı metin okuma, aynı Skor ve EnİyiK.
            # Dosya hazırlıktan sonra sabit; ölçümde tek ASK çalışır.
            s = s.replace("mmapVektorDosyasi(", "uye2Tampon(").replace("munmapVektorDosyasi(", "uye2Birak(")
            konum = s.rindex("\n",0,s.index(alan[0]))
            s = s[:konum] + '\n\tif err := uye2Oku(d.vektorDosya, '+alan[0]+'); err != nil {return nil, err}\n' + s[konum:]
            if "uye2Tampon(" not in s or "uye2Birak(" not in s:
                raise ValueError("mmap yardımcıları bulunamadı.")
        derle(tmp, mod, "dugum", {yol:s,"dugum/uye2_gecici_sayac.go":SAYAC})

def veri_uret(tmp, veri, n):
    print("Yeni geçici depoda", n, "kayıt üretiliyor. Birikimli yazma; iki dosya sonunda fsync.", flush=True)
    # Yalnızca yeni oluşturulan dosyalara, metinKaydi ve vektorKaydi biçimlerinde yaz.
    with (veri/"metin.dat").open("xb") as m, (veri/"vektor.dat").open("xb") as v:
        for bas in range(1, n+1, 4096):
            son = min(bas+4096,n+1)
            satirlar = [(SORU if i==n else "Masal kahramanı %d köprüye ulaştı." % i).encode()
                        for i in range(bas,son)]
            veri_blok = sp.run([tmp/"sahte-embedder"], input=b"\n".join(satirlar)+b"\n",
                                stdout=sp.PIPE,check=True).stdout
            hazir, _, ham = veri_blok.partition(b"\n")
            if not hazir.strip().endswith(b" 384") or len(ham)!=len(satirlar)*BAYT:
                raise ValueError("sahte-embedder çıktı boyutu yanlış.")
            for j,b in enumerate(satirlar):
                i = bas+j
                m.write(struct.pack("<QII",i,len(b),binascii.crc32(b))+b)
                v.write(struct.pack("<Q",i)+ham[j*BAYT:(j+1)*BAYT])
            if (bas-1)//100000 != (son-1)//100000 or son == n+1:
                print("  %d / %d" % (son-1,n),flush=True)
        for f in (m,v):
            f.flush()
            os.fsync(f.fileno())
    if (veri/"vektor.dat").stat().st_size != KAYIT*n:
        raise ValueError("vektor.dat boyutu beklenenden farklı.")

def adres():
    with socket.socket() as s:
        s.bind(("127.0.0.1",0))
        return "127.0.0.1:"+str(s.getsockname()[1])

@contextmanager
def servis(cmd,tmp,ad):
    log = tmp/(ad+".log")
    with log.open("wb") as f:
        p = sp.Popen(cmd,cwd=tmp,stdout=f,stderr=sp.STDOUT,
                     env={k:v for k,v in os.environ.items() if k not in
                          ("VERI","KOPYA","KOPYA_SAYISI","EMBEDDER","URETICI","YERLESIM")})
        try:
            yield p,log
        except Exception:
            print("Sunucu günlüğü:",log.read_text(errors="replace")[-1100:],file=sys.stderr)
            raise
        finally:
            if p.poll() is None:
                p.terminate()
                try:
                    p.wait(8)
                except sp.TimeoutExpired:
                    p.kill()
                    p.wait()

def baglan(adr):
    return socket.create_connection(("127.0.0.1",int(adr.split(":")[1])),timeout=120)

def hazir_bekle(adr,n,procs):
    sinir = time.monotonic()+180
    son = ""
    while time.monotonic()<sinir:
        if any(p.poll() is not None for p in procs):
            raise RuntimeError("Ölçüm servisi erken kapandı.")
        try:
            with baglan(adr) as c, c.makefile("rb") as f:
                c.settimeout(3)
                c.sendall(b"STATS\n")
                satirlar=[]
                for _ in range(8):
                    satir=f.readline().decode().strip()
                    satirlar.append(satir)
                    if not satir or satir.startswith("TOPLAM "):
                        break
                son=" / ".join(satirlar)
                if (len(satirlar)==2 and satirlar[-1]==f"TOPLAM {n}" and
                    re.fullmatch(r"DUGUM 1 \S+ (?:CANLI|LIVE) "+str(n),satirlar[0])):
                    return
        except OSError:
            pass
        time.sleep(.25)
    raise RuntimeError("Tek düğüm ve katalog sayısı doğrulanamadı: "+son)

def onbellek(tmp, dosya, islem):
    s=sp.check_output([tmp/"onbellek",islem,dosya],text=True)
    m=re.search(r"(\d+)\s*/\s*(\d+)",s)
    if not m or int(m[2])==0:
        raise RuntimeError("Sayfa durumu alınamadı: "+s)
    return 100*int(m[1])/int(m[2])

def sorgula(istemci,gunluk,n):
    bas=gunluk.stat().st_size
    with baglan(istemci) as c, c.makefile("rb") as f:
        komut=("ASK 10 "+SORU+"\n").encode()
        t=time.perf_counter_ns()
        c.sendall(komut)
        baslik=f.readline().strip()
        if baslik!=b"RESULTS 10 1/1":
            raise ValueError("Beklenen RESULTS 10 1/1, gelen: "+repr(baslik))
        yanit=[f.readline().strip() for _ in range(K)]
        ms=(time.perf_counter_ns()-t)/1e6
    ids=[int(b.split(maxsplit=1)[0]) for b in yanit]
    if len(set(ids))!=K or min(ids)<1 or max(ids)>n or n not in ids:
        raise ValueError("Sorgu cevabında tam eşleşen kayıt bulunamadı: "+str(ids))
    with gunluk.open("rb") as f:
        f.seek(bas)
        sayac=re.findall(rb"UYE2_OLCUM (\d+) (\d+) (\d+)", f.read())
    if len(sayac)!=1:
        raise RuntimeError("Beklenen tek Ara ölçümü alınamadı.")
    ns,minor,major=map(int,sayac[0])
    return yanit,ms,ns/1e6,minor,major

def deney(tmp,veri,mod,n,tekrar,yaz,dogrula):
    # Her soğuk çalışmada düğüm yeniden açılır; vektor.dat sayfaları için
    # sadece projedeki dosya bazlı onbellek bosalt/durum kullanılır.
    istemci,kume,dugum=adres(),adres(),adres()
    while len({istemci,kume,dugum})<3:
        istemci,kume,dugum=adres(),adres(),adres()
    kd=Path(tempfile.mkdtemp(dir=tmp))
    ayar=kd/"kume.conf"
    ayar.write_text("KOPYA=1\nYERLESIM=basit\nEMBEDDER="+str(tmp/"sahte-embedder")+
                    "\nURETICI=\nVERI="+str(kd/"veri")+"\n")
    kcmd=[tmp/"koordinator","-conf",ayar,"-istemci",istemci,"-kume",kume]
    dcmd=[tmp/mod,"-ad","dugum-1","-depo","disk","-veri",veri,
          "-koordinator",kume,"-dinle",dugum,"-ilan",dugum]
    dosya=veri/"vektor.dat"
    with servis(kcmd,tmp,"koord") as (kp,_), servis(dcmd,tmp,"dugum") as (dp,log):
        hazir_bekle(istemci,n,[kp,dp])
        # İki yöntemde de bir ısınma. Read tamponu böylece önceden ayrılmıştır.
        # İlk mmap taraması sonrası sayfa tabloları bırakılır; dosyanın
        # önbelleği, aşağıda yalnızca geçici vektor.dat için boşaltılır.
        cevap,*_=sorgula(istemci,log,n)
        dogrula(cevap)
        for tur in range(1,tekrar+1):
            if tur==1:
                pct=onbellek(tmp,dosya,"bosalt")
                hedef="soguk"
            else:
                pct=onbellek(tmp,dosya,"durum")
                hedef="sicak"
            gecerli=(pct==0.0 if hedef=="soguk" else pct==100.0)
            cevap,ms,ara,minor,major=sorgula(istemci,log,n)
            dogrula(cevap)
            yaz(mod,hedef,tur,pct,gecerli,ms,ara,minor,major,cevap)

def calistir(n,tekrar):
    if not (ROOT/"go.mod").is_file() or not (ROOT/"dugum/disk.go").is_file():
        raise ValueError("Önce cd ~/vektor-deposu komutunu çalıştır.")
    if not sys.platform.startswith("linux"):
        raise ValueError("Bu aracı Windows PowerShell yerine Ubuntu/WSL terminalinden çalıştır.")
    bos=shutil.disk_usage(ROOT).free
    if bos < (KAYIT+100)*n+300_000_000:
        raise ValueError("WSL diskinde yeterli boş alan yok. Tam deney için en az 2 GB ayır.")
    if n>=1_000_000:
        print("Tam ölçüm: ayrı geçici depo, yaklaşık 1,6 GB disk. Read için 1,54 GB ek RAM.",flush=True)
    else:
        print("KÜÇÜK KONTROL — bu sonuçlar T5/M1 teslim ölçümü değildir.",flush=True)
    # Depo içinde yalnızca geçici, benzersiz bir dizin oluşturulur.
    with tempfile.TemporaryDirectory(dir=ROOT,prefix=".uye2-gecici-") as klasor:
        tmp=Path(klasor)
        hazirla(tmp,n)
        veri=tmp/"depo"
        veri.mkdir()
        veri_uret(tmp,veri,n)
        # Sonuçları proje dışında, ayrı bir dizinde tut.
        dizin=Path(tempfile.mkdtemp(dir=Path.home(),prefix="uye2-sonuc-"))
        print("Sonuç klasörü:",dizin,flush=True)
        with (dizin/"makine.txt").open("w") as f:
            print(platform.platform(),platform.processor(),file=f)
            print("Komut:", " ".join(sys.argv),file=f)
            print("Tek düğüm, basit yerleşim, geçici katalog ve toplu yükleme; sahte-embedder.",file=f)
            print("Sorgu: ASK 10 "+SORU,file=f)
            for cmd in (["go","version"],["git","rev-parse","--short","HEAD"],["lscpu"],["lsblk","-o","NAME,TYPE,SIZE,MODEL,ROTA"],["df","-T","."],["free","-h"]):
                if shutil.which(cmd[0]):
                    sp.run(cmd,stdout=f,stderr=sp.STDOUT)
        referans=[]
        def dogrula(cevap):
            if not referans:
                referans.extend(cevap)
                (dizin/"ilk10.txt").write_bytes(b"\n".join(cevap)+b"\n")
            if cevap!=referans:
                raise ValueError("İlk 10 sonuç değişti. Raporu kullanma.")
        gruplar={}
        with (dizin/"olcum.csv").open("w",newline="") as f:
            csvy=csv.writer(f)
            csvy.writerow(["n","yontem","hedef","tekrar","once_bellekte_yuzde","dogrulandi",
                           "ask_ms","ara_ms","minor","major","id_listesi"])
            def yaz(mod,hedef,tur,pct,gecerli,ms,ara,minor,major,cevap):
                ids=" ".join(b.decode().split()[0] for b in cevap)
                dogru="evet" if gecerli else "hayir"
                csvy.writerow([n,mod,hedef,tur,pct,dogru,round(ms,4),round(ara,4),minor,major,ids])
                f.flush()
                durum="" if gecerli else " [önbellek koşulu doğrulanmadı]"
                print(f"{mod:4s} {hedef} %{pct:.3f}  ASK={ms:.2f} ms  Ara={ara:.2f} ms  minor={minor} major={major}"+durum,flush=True)
                if gecerli:
                    gruplar.setdefault((mod,hedef),[]).append((ms,ara,minor,major))
            for tur in range(tekrar):
                print("Ölçüm turu %d/%d" % (tur+1,tekrar), flush=True)
                for mod in (("mmap","read") if tur%2==0 else ("read","mmap")):
                    deney(tmp,veri,mod,n,2,yaz,dogrula)
        with (dizin/"ozet.txt").open("w") as f:
            def bildir(m):
                print(m)
                print(m,file=f)
            bildir(f"{n} kayıt | ASK 10 | tek disk düğümü | aynı 10 sonuç doğrulandı.")
            for mod in ("mmap","read"):
                for hal in ("sicak","soguk"):
                    liste=gruplar.get((mod,hal),[])
                    if len(liste)<3:
                        bildir(f"{mod} {hal}: {len(liste)} doğrulanmış tekrar; ortalama için yetersiz.")
                        continue
                    a,b,c,d=map(statistics.mean,zip(*liste))
                    bildir(f"{mod} {hal} ({len(liste)} tekrar): ASK {a:.2f} ms | Ara {b:.2f} ms | minor {c:.1f} | major {d:.1f}")
                    if n==1_000_000 and mod=="mmap" and hal=="sicak":
                        bildir("Sıcak mmap ASK 10 < 2 sn olan tekrar: %d/%d"%
                               (sum(x[0]<2000 for x in liste),len(liste)))
            bildir("Not: ASK TCP istemci süresi; page fault sayıları yalnız düğümün Ara çağrısı için getrusage farkıdır.")
        print("Geçici veri siliniyor. Kalıcı çıktı:",dizin,flush=True)

if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--n",type=int,default=10000,help="kayıt sayısı, varsayılan 10000 (kontrol)")
    p.add_argument("--tekrar",type=int,default=3,help="her durum için tekrar sayısı")
    a=p.parse_args()
    if not 10 <= a.n <= 1_000_000 or not 1 <= a.tekrar <= 100:
        p.error("n: 10..1000000, tekrar: 1..100")
    try:
        calistir(a.n,a.tekrar)
    except (OSError,RuntimeError,ValueError,sp.CalledProcessError) as e:
        sys.exit("Ölçüm durdu: "+str(e))

