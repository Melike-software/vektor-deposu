#!/usr/bin/env python3
"""WSL: python3 teslim_kontrol.py [t4|m3|t1|hepsi] [git-repo]
Varsayılan: T4 + M3. 'hepsi': T1 + T4 + M3 (T2/T3'ü tekrarlamaz).
Yerel origin/main'in salt okunur bir arşivini kullanır; ağdan kod çekmez.
Mevcut Compose projelerine dokunmaz. T4 sadece yeni test koordinatörüne
SIGKILL gönderir. Yalnızca oluşturduğu geçici projenin birimlerini temizler.
Docker Desktop, Git, Ubuntu/WSL ve Python 3.10+ gerektirir.
"""
import csv, datetime, io, json, os, platform, re, subprocess
import sys, tempfile, time, uuid, zipfile
from pathlib import Path

def check(ok, msg):
    if not ok:
        raise RuntimeError(msg)

def run(*cmd, cwd=None, env=None, data=None, timeout=600):
    res = subprocess.run(cmd, cwd=cwd, env=env, input=data, text=True,
                         encoding="utf-8", errors="replace", capture_output=True,
                         timeout=timeout)
    if res.returncode:
        raise RuntimeError(f"{' '.join(cmd[:8])}: {(res.stderr or res.stdout)[-1400:]}")
    return res.stdout

def verify(got, wanted, name):
    check(len(got)==len(wanted), f"{name}: {len(got)}/{len(wanted)} yanıt")
    for i,(a,b) in enumerate(zip(got,wanted),1):
        check(a==b, f"{name} #{i}: {a!r}, beklenen: {b!r}")

def askcheck(lines):
    check(len(lines)==1100, f"100 ASK için 1100 satır bekleniyor, gelen: {len(lines)}")
    for i in range(0,1100,11):
        check(lines[i]=='RESULTS 10 2/2', f"ASK {i//11+1}: {lines[i]}")
        ids=[int(s.split()[0]) for s in lines[i+1:i+11]]
        check(len(set(ids))==10 and all(1<=j<=1000 for j in ids),"Geçersiz ASK sonuçları")

def counts(raw):
    d={}
    for line in raw.splitlines():
        a=line.split()
        if a and a[-1]=='total' and len(a)>=5:
            d['total']=sum(v for k,v in d.items() if k!='total')
        elif len(a) in (5,6) and a[0].replace('.','').isdigit() and a[3].isdigit():
            d[a[-1]]=int(a[3])
    check(d.get('total',0)>0 and len(d)>1, "strace özeti eksik veya boş")
    return d

def command(cmds):
    raw=dc('exec','-T','koordinator','nc','-N','127.0.0.1','7000',
           data='\n'.join([*cmds,'QUIT','']),timeout=900).splitlines()
    check(raw and raw[-1]=='BYE',f"Protokol yanıtı yarıda kaldı: {raw[-3:]}")
    return raw[:-1]

def stats(n,total,distribution=True):
    last=''; until=time.monotonic()+55
    while time.monotonic()<until:
        try:
            raw=command(['STATS'])
            last='\n'.join(raw)
            rows=[s.split() for s in raw if s.startswith('DUGUM ')]
            if (len(rows)==n and len({r[2] for r in rows})==n
                    and all(r[3]=='CANLI' and not r[2].startswith('127.') for r in rows)
                    and f'TOPLAM {total}' in raw
                    and (not distribution or sum(int(r[4]) for r in rows)==total*2)):
                log(last)
                return [int(r[4]) for r in rows]
        except (RuntimeError,ValueError,IndexError,subprocess.TimeoutExpired) as e:
            last=str(e)
        time.sleep(2)
    raise RuntimeError('Küme hazır olmadı; son durum: '+last)

def records(n):
    return [f'kayit {i} dagitik depo kontrolu' for i in range(1,n+1)]

def add(n):
    texts=records(n)
    for start in range(0,n,500):
        batch=texts[start:start+500]
        verify(command([f'ADD {j} {s}' for j,s in enumerate(batch,start+1)]),
               ['OK']*len(batch),f'ADD başlangıç {start+1}')
        log(f'ADD: {start+len(batch)}/{n} OK')

def t4():
    add(5000)
    log('T4: 5000 OK alındı; sadece geçici koordinatör SIGKILL ile kapatılıyor.')
    dc('kill','-s','SIGKILL','koordinator')
    dc('start','koordinator')
    stats(5,5000)
    expected=records(5000)
    for j in range(0,5000,500):
        verify(command([f'GET {i}' for i in range(j+1,j+501)]),
               ['TEXT '+s for s in expected[j:j+500]], f'GET başlangıç {j+1}')
    verify(command(['ADD 5001 kurtarma sonrasi yeni kayit','GET 5001']),
           ['OK','TEXT kurtarma sonrasi yeni kayit'],'Yeni kayıt')
    log('T4 GECTI: 5000/5000 ADD OK → koordinatör SIGKILL → yeniden başlatma → '
        '5000/5000 GET doğru metin; ADD 5001 ve GET 5001 başarılı.')

def t1():
    add(10000)
    vals=stats(5,10000)
    check(all(3200<=v<=4800 for v in vals),'Dağılım tolerans dışında')
    log('T1 GECTI: 10000/10000 OK; R=2, toplam 20000 kopya, ortalama 4000, sınır 3200–4800.')
    for i,x in enumerate(vals,1):
        log(f'Düğüm {i}: {x}, sapma %{100*(x-4000)/4000:+.2f}')

def m3(tek):
    # R=2 ve iki canlı düğüm: izlenen tek düğüm her isteği alır.
    path=source/'m3-girdi.txt'
    path.write_text('\n'.join([f'ADD {i} {s}' for i,s in enumerate(records(1000),1)]
                          +[f'ASK 10 kontrol sorusu {j}' for j in range(100)]+['QUIT','']))
    trace=source/'scripts/strace-dugum.sh'
    check(trace.is_file(),'scripts/strace-dugum.sh bulunamadı.')
    raw=run('bash',str(trace),'1','sh','-ec','nc -N 127.0.0.1 7000 < /kod/m3-girdi.txt',
            cwd=source,env=env,timeout=600)
    (out/f'm3-{tek}-yanitlar.txt').write_text(raw)
    a,sep,_=raw.partition('BYE\n')
    check(sep,'M3: yük programının son yanıtı eksik; ham çıktıyı kontrol edin.')
    answers=a.splitlines()
    verify(answers[:1000],['OK']*1000,'M3 ADD')
    askcheck(answers[1000:])
    trace_txt=(source/'strace-dugum-1.txt').read_text()
    (out/f'm3-{tek}-strace.txt').write_text(trace_txt)
    d=counts(trace_txt)
    stats(2,1000)
    log(f'M3 tur {tek}: 1000 OK, 100 ASK (2/2); izlenen düğüm 1, strace -c -f: {d["total"]} çağrı.')
    return d

def report(ds):
    check(len(ds)==3,'Üç tam ölçüm yok')
    with (out/'m3-ortalama.csv').open('w',newline='') as f:
        w=csv.writer(f)
        w.writerow(['syscall','tur1','tur2','tur3','ortalama'])
        for key in sorted(set().union(*ds)):
            v=[d.get(key,0) for d in ds]
            w.writerow([key,*v,round(sum(v)/3,2)])
            if key in ['total','fsync','fdatasync','write','pwrite64','read','pread64','mmap','munmap','futex']:
                log(f'{key}: {v} ortalama={sum(v)/3:.2f}')
    log('M3: Üç turun ham sonuçları ve ortalamaları kaydedildi. Sistem çağrılarını README için yorumlayın.')

def experiment(label,n,fn):
    global env,dc
    p='meliketest'+uuid.uuid4().hex[:12]
    env=dict(os.environ,COMPOSE_PROJECT_NAME=p,DEPO='disk',EMBEDDER='sahte-embedder',
             DUGUM_SAYISI=str(n),URETICI='')
    for key in ['COMPOSE_FILE','COMPOSE_PROFILES','COMPOSE_ENV_FILES','COMPOSE_REMOVE_ORPHANS']:
        env.pop(key,None)
    file=source/'docker-compose.yml'
    args=['docker','compose','-p',p,'-f',str(file)]
    cfg=json.loads(run(*args,'config','--format','json',cwd=source,env=env))
    check(cfg['name']==p,'Proje adı beklenenden farklı')
    check(all(v.get('name','').startswith(p+'_') and not v.get('external') for v in cfg['volumes'].values()),
          'Paylaşılan Docker birimi kullanılmayacak.')
    check(not any(s.get('container_name') or s.get('ports') for s in cfg['services'].values()),
          'Sabit port veya konteyner adı bulundu, çalıştırılmadı.')
    def dc(*a,**kw):
        return run(*args,*a,cwd=source,env=env,**kw)
    log(f'\n{label} | {p} | {n} düğüm, R=2, disk, shard, sahte-embedder')
    try:
        dc('up','-d','--no-deps','koordinator')
        time.sleep(3)
        dc('up','-d','--no-deps','--scale',f'dugum={n}','dugum')
        stats(n,0)
        settings=dc('logs','--no-color','koordinator')
        check('YERLESIM=shard' in settings and 'KOPYA=2' in settings and 'sahte-embedder' in settings,
              'Beklenen ayarlar başlatma günlüğünde görülmedi.')
        check(dc('logs','--no-color','dugum').count('depo: disk')>=n,'Disk deposu doğrulanamadı.')
        result=fn()
        return result
    finally:
        try:
            (out/(label+'-docker.log')).write_text(dc('logs','--no-color','--tail','80'))
        except Exception as exc:
            log(f'Log alınamadı: {exc}')
        # Yalnız bu araç tarafından üretilen benzersiz projenin test verileri.
        dc('down','--volumes',timeout=150)

def main():
    global source,out
    mode=sys.argv[1].lower() if len(sys.argv)>1 else 'son'
    check(mode in ('son','t1','t4','m3','hepsi'),'Kullanım: python3 teslim_kontrol.py [son|t1|t4|m3|hepsi] [repo]')
    if len(sys.argv)>2:
        repo=Path(sys.argv[2]).expanduser()
    else:
        repo=Path.cwd() if (Path.cwd()/'kume.conf').is_file() else Path.home()/'vektor-deposu'
    rev=run('git','rev-parse','--verify','origin/main^{commit}',cwd=repo).strip()
    out=Path(tempfile.mkdtemp(prefix='vektor-sonuc-',dir=Path.home()))
    log('Sonuç klasörü: '+str(out))
    log('Kaynak: yerel origin/main '+rev+' | '+datetime.datetime.now().astimezone().isoformat())
    log(platform.platform()+' | '+run('docker','--version').strip()+' | '+run('docker','compose','version').strip())
    log(next((x for x in Path('/proc/cpuinfo').read_text().splitlines() if 'model name' in x),'CPU bilgisi yok'))
    log('Fiziksel disk modelini Windows üzerinden ayrıca not edin.')
    with tempfile.TemporaryDirectory(prefix='melike-test-',dir=Path.home()) as tmp:
        source=Path(tmp)
        data=subprocess.check_output(['git','archive','--format=zip',rev],cwd=repo)
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            z.extractall(source)
        conf=(source/'kume.conf').read_text()
        check('YERLESIM=shard' in conf.splitlines() and 'KOPYA=2' in conf.splitlines(),
              'origin/main ayarları shard ve 2 kopya değil. Dalı kontrol edin.')
        # Yalnız geçici kopyada dış portları kaldır. T2/T3 projesine dokunma.
        f=source/'docker-compose.yml'
        y,n=re.subn(r'(?m)^    ports:[ \t]*\n(?:      - [^\n]+\n)+','',f.read_text())
        check(n==1,'Beklenmedik Compose dosyası; port çakışmasını önlemek için duruldu.')
        f.write_text(y)
        # Derleme yalnızca bir kez; bütün turlar aynı imajları kullanır.
        ident='derle'+uuid.uuid4().hex[:12]
        log('İmajlar derleniyor…')
        run('docker','compose','-p',ident,'-f',str(f),'build','koordinator','dugum',cwd=source,timeout=900)
        for target in ['koordinator','dugum']:
            y,reps=re.subn(r'(?m)^    build:\n      context: \.\n      target: '+target+r'[ \t]*$',
                           '    image: '+ident+'-'+target+'\n    pull_policy: never',y)
            check(reps==1,'Docker yapılandırması beklenenden farklı: '+target)
        f.write_text(y)
        check(not (source/'compose.yaml').exists() and not (source/'compose.yml').exists()
              and not list(source.glob('*compose.override.y*ml')),'Beklenmeyen Compose dosyaları')
        if mode in ('hepsi','t1'): experiment('T1',5,t1)
        if mode in ('hepsi','son','t4'): experiment('T4',5,t4)
        if mode in ('hepsi','son','m3'):
            report([experiment('M3-'+str(i),2,lambda:m3(i)) for i in range(1,4)])
        for target in ['koordinator','dugum']:
            try:
                run('docker','image','rm',ident+'-'+target,timeout=30)
            except RuntimeError:
                log('Geçici imaj etiketi kaldı: '+ident+'-'+target)
    log('İşlem tamamlandı. Sonuçlar: '+str(out))

out=None
def log(s):
    print(s,flush=True)
    if out:
        with (out/'ozet.txt').open('a',encoding='utf-8') as f:
            print(s,file=f)

if __name__=='__main__':
    try: main()
    except (RuntimeError, OSError, subprocess.SubprocessError, ValueError, KeyboardInterrupt) as e:
        log('DURDU — başarısız veya eksik aşamayı geçti saymayın: '+str(e))
        sys.exit(1)
