#!/usr/bin/env bash
# T3'ün düğüm tarafı: ADD yükü sürerken rastgele bir düğümü kill -9 ile öldürür,
# yeniden başlatır ve OK almış BÜTÜN kayıtların GET ile okunduğunu doğrular.
#
# Kullanım (Ubuntu'da, küme DEPO=disk ile çalışırken):  bash scripts/t3-dugum.sh [adet]
set -euo pipefail

n=${1:-3000}
proje=${PROJE:-vektor-deposu}
port=${PORT:-7000}
kurban="$proje-dugum-$((RANDOM % 5 + 1))"
ilk=$(($(date +%s) * 100000)) # her çalıştırmada farklı id'ler
g=$(mktemp -d)
trap 'rm -rf "$g"' EXIT

# 1. Yükü arka planda başlat
for ((i = 0; i < n; i++)); do
    echo "ADD $((ilk + i)) T3 cümlesi $i: ejderha kuleye uçtu."
done >"$g/ekle"
nc -N 127.0.0.1 "$port" <"$g/ekle" >"$g/cevap" &
yuk=$!

# 2. Yük sürerken öldür, 2 saniye sonra yeniden başlat
sleep 1
echo "kill -9: $kurban"
docker kill -s KILL "$kurban" >/dev/null
if ! kill -0 "$yuk" 2>/dev/null; then
    echo "yük düğüm ölmeden bitti; daha büyük bir adet veriniz" >&2
    docker start "$kurban" >/dev/null
    exit 1
fi
sleep 2
docker start "$kurban" >/dev/null
wait "$yuk"

# 3. OK almış kayıtları ayır (cevaplar istek sırasıyla gelir)
paste -d' ' "$g/ekle" "$g/cevap" | grep ' OK$' >"$g/ok" || true
ok=$(wc -l <"$g/ok")
echo "gönderilen: $n   OK: $ok   OK almayan: $((n - ok))"

# 4. Düğüm kümeye dönsün, sonra her OK kaydı oku ve metnini karşılaştır
sleep 8
sed -E 's/^ADD ([0-9]+) .*/GET \1/' "$g/ok" | nc -N 127.0.0.1 "$port" >"$g/gelen"
sed -E 's/^ADD [0-9]+ (.*) OK$/TEXT \1/' "$g/ok" >"$g/beklenen"

if [[ $ok -gt 0 ]] && cmp -s "$g/beklenen" "$g/gelen"; then
    echo "T3 (düğüm tarafı): GECTI"
else
    echo "T3 (düğüm tarafı): KALDI"
    diff "$g/beklenen" "$g/gelen" | head -5 || true
    exit 1
fi