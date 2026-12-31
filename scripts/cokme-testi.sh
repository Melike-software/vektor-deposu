#!/usr/bin/env bash
set -euo pipefail

# Ayarlar (isteğe bağlı ortam değişkeniyle değiştirilebilir)
KOORD_HOST="${KOORD_HOST:-localhost}"
KOORD_PORT="${KOORD_PORT:-7000}"
KONT_DUGUM="${KONT_DUGUM:-vektor-deposu-dugum-3}"
TOPLAM_T2="${TOPLAM_T2:-10000}"
TOPLAM_T3="${TOPLAM_T3:-2000}"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

# Koordinatöre tek komut gönderip cevap almak için yardımcı fonksiyon
komut_gonder() {
    printf "%s\n" "$1" | docker compose exec -T koordinator nc -w 5 "$KOORD_HOST" "$KOORD_PORT" | tr -d '\r'
}

echo "=== T2 Testi Başlıyor (R=2, 1 düğüm kill -9, ${TOPLAM_T2} GET + 20 ASK) ==="

# 1) T2 verilerini yükle ve OK alanları kaydet
T2_OK="$TMP_DIR/t2_ok.txt"
: > "$T2_OK"

python3 - "$TOPLAM_T2" "$T2_OK" <<'EOF'
import socket, sys

toplam = int(sys.argv[1])
ok_dosya = sys.argv[2]

with socket.create_connection(("127.0.0.1", 7000), timeout=10) as s, open(ok_dosya, "w") as f:
    r = s.makefile("r", encoding="utf-8", errors="replace")
    for i in range(1, toplam + 1):
        metin = f"t2 test cumlesi numara {i}"
        s.sendall(f"ADD {i} {metin}\n".encode("utf-8"))
        cevap = r.readline().strip()
        if cevap == "OK":
            f.write(f"{i}\t{metin}\n")
EOF

# 2) Çökmeden önce 20 sabit ASK 10 sorgusunun id listelerini kaydet
ONCEKI_ASK="$TMP_DIR/onceki_ask.txt"
: > "$ONCEKI_ASK"
for q in $(seq 1 20); do
    printf "ASK 10 t2 test cumlesi numara %d\n" "$((q * 100))" | \
        docker compose exec -T koordinator nc -w 5 "$KOORD_HOST" "$KOORD_PORT" | \
        awk 'NR>1 {print $1}' | paste -sd, - >> "$ONCEKI_ASK"
done

# 3) 1 düğümü kill -9 ile öldür ve kalp atışı zaman aşımını (6 sn) bekle
echo "Düğüm öldürülüyor: $KONT_DUGUM"
docker kill -s KILL "$KONT_DUGUM" >/dev/null
sleep 7

# 4) 10.000 GET doğrulaması
T2_HATA=$(python3 - "$T2_OK" <<'EOF'
import socket, sys

ok_dosya = sys.argv[1]
hatali = []
with socket.create_connection(("127.0.0.1", 7000), timeout=10) as s, open(ok_dosya) as f:
    r = s.makefile("r", encoding="utf-8", errors="replace")
    for line in f:
        id_str, beklenen = line.rstrip("\n").split("\t", 1)
        s.sendall(f"GET {id_str}\n".encode("utf-8"))
        cevap = r.readline().strip()
        if cevap != f"TEXT {beklenen}":
            hatali.append(id_str)
print(len(hatali))
EOF
)

# 5) Çökmeden sonraki 20 ASK 10 sorgusunu karşılaştır
SONRAKI_ASK="$TMP_DIR/sonraki_ask.txt"
: > "$SONRAKI_ASK"
for q in $(seq 1 20); do
    printf "ASK 10 t2 test cumlesi numara %d\n" "$((q * 100))" | \
        docker compose exec -T koordinator nc -w 5 "$KOORD_HOST" "$KOORD_PORT" | \
        awk 'NR>1 {print $1}' | paste -sd, - >> "$SONRAKI_ASK"
done

if [[ "$T2_HATA" -eq 0 ]] && diff -q "$ONCEKI_ASK" "$SONRAKI_ASK" >/dev/null; then
    echo "T2 (1 düğüm kill -9, ${TOPLAM_T2} GET + 20 ASK):  GECTI"
else
    echo "T2 (1 düğüm kill -9, ${TOPLAM_T2} GET + 20 ASK):  KALDI  (hatalı GET: ${T2_HATA})"
fi

# T3 için öldürülen düğümü tekrar başlat
docker start "$KONT_DUGUM" >/dev/null
sleep 4

echo "=== T3 Testi Başlıyor (ADD yükü altında kill -9 ve yeniden başlatma) ==="

T3_OK="$TMP_DIR/t3_ok.txt"
: > "$T3_OK"

# Arka planda ADD yükü gönder (id'ler 20001'den başlasın)
python3 - "$TOPLAM_T3" "$T3_OK" <<'EOF' &
import socket, sys

toplam = int(sys.argv[1])
ok_dosya = sys.argv[2]

with socket.create_connection(("127.0.0.1", 7000), timeout=10) as s, open(ok_dosya, "w") as f:
    r = s.makefile("r", encoding="utf-8", errors="replace")
    for i in range(20001, 20001 + toplam):
        metin = f"t3 yuk cumlesi {i}"
        s.sendall(f"ADD {i} {metin}\n".encode("utf-8"))
        cevap = r.readline().strip()
        if cevap == "OK":
            f.write(f"{i}\t{metin}\n")
EOF
YUK_PID=$!

# Yük sürerken kısa bekleyip düğümü öldür ve yeniden başlat
sleep 2
echo "Yük altında düğüm öldürülüyor: $KONT_DUGUM"
docker kill -s KILL "$KONT_DUGUM" >/dev/null
sleep 3
echo "Düğüm yeniden başlatılıyor: $KONT_DUGUM"
docker start "$KONT_DUGUM" >/dev/null

# Yükün bitmesini bekle
wait "$YUK_PID" || true
sleep 3

# OK almış her ID'yi GET ile doğrula
T3_EKSIK=$(python3 - "$T3_OK" <<'EOF'
import socket, sys

ok_dosya = sys.argv[1]
eksik = []
with socket.create_connection(("127.0.0.1", 7000), timeout=10) as s, open(ok_dosya) as f:
    r = s.makefile("r", encoding="utf-8", errors="replace")
    for line in f:
        id_str, beklenen = line.rstrip("\n").split("\t", 1)
        s.sendall(f"GET {id_str}\n".encode("utf-8"))
        cevap = r.readline().strip()
        if cevap != f"TEXT {beklenen}":
            eksik.append(id_str)
print(f"{len(eksik)} {' '.join(eksik[:10])}")
EOF
)

EKSIK_SAYI=$(echo "$T3_EKSIK" | awk '{print $1}')
if [[ "$EKSIK_SAYI" -eq 0 ]]; then
    echo "T3 (yük altında kill -9 ve yeniden başlatma):  GECTI"
else
    echo "T3 (yük altında kill -9 ve yeniden başlatma):  KALDI  (OK almış ${T3_EKSIK})"
fi
