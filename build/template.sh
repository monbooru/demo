#!/bin/sh
set -eu

fail() { echo "template.sh: $1" >&2; exit 1; }
[ $# -ge 1 ] || fail "usage: build/template.sh OUT [--monbooru TAG] [--monloader TAG]"
OUT=$(mkdir -p "$1" && cd "$1" && pwd)
shift
MB_TAG=
ML_TAG=
while [ $# -gt 0 ]; do
    case "$1" in
        --monbooru) MB_TAG=$2; shift 2 ;;
        --monloader) ML_TAG=$2; shift 2 ;;
        *) fail "unknown argument $1" ;;
    esac
done
for tool in curl unzip tar zstd bwrap python3 go; do
    command -v "$tool" >/dev/null 2>&1 || fail "$tool is needed"
done
case $(uname -m) in
    x86_64) ARCH=amd64 ;;
    aarch64) ARCH=arm64 ;;
    *) fail "no release for $(uname -m)" ;;
esac
cd "$(dirname "$0")/.."
REPO=$(pwd)
WORK=$(mktemp -d "${TMPDIR:-/tmp}/demo-template.XXXXXX")
trap 'rm -rf "$WORK"' EXIT INT TERM

latest_tag() {
    curl -fsSL "https://api.github.com/repos/monbooru/$1/releases/latest" \
        | python3 -c 'import json,sys; print(json.load(sys.stdin)["tag_name"])'
}
fetch_release() {
    app=$1; tag=$2; dir=$WORK/rel-$app
    base="https://github.com/monbooru/$app/releases/download/$tag"
    mkdir -p "$dir"
    curl -fsSL -o "$dir/SHA256SUMS" "$base/SHA256SUMS"
    asset=$(awk '{print $2}' "$dir/SHA256SUMS" | grep "^${app}_${tag#v}_portable_lite_linux_${ARCH}\.tar\.[gx]z\$") || fail "no lite archive in $app $tag"
    curl -fsSL -o "$dir/$asset" "$base/$asset"
    (cd "$dir" && grep " $asset\$" SHA256SUMS | sha256sum -c --quiet -) || fail "checksum mismatch for $asset"
    tar -xf "$dir/$asset" -C "$dir"
    find "$dir" -type f -name "$app" -perm -u+x | head -n 1
}
[ -n "$MB_TAG" ] || MB_TAG=$(latest_tag monbooru)
[ -n "$ML_TAG" ] || ML_TAG=$(latest_tag monloader)
echo "template.sh: monbooru $MB_TAG, monloader $ML_TAG, linux $ARCH"
MB_BIN=$(fetch_release monbooru "$MB_TAG")
ML_BIN=$(fetch_release monloader "$ML_TAG")
[ -n "$MB_BIN" ] && [ -n "$ML_BIN" ] || fail "no binary in a release archive"

ROOT=$WORK/root
mkdir -p "$ROOT/app" "$ROOT/gallery" "$ROOT/data/default" "$ROOT/config/themes/demo" "$ROOT/mldata" "$ROOT/models" "$ROOT/tmp" "$ROOT/run/demo" "$ROOT/proc" "$ROOT/dev" "$ROOT/etc"
cp "$MB_BIN" "$ROOT/app/monbooru"
cp "$ML_BIN" "$ROOT/app/monloader"
for tool in ffmpeg ffprobe; do
    [ -x "$(dirname "$MB_BIN")/$tool" ] && cp "$(dirname "$MB_BIN")/$tool" "$ROOT/app/$tool"
done
(cd gate && CGO_ENABLED=0 go build -trimpath -ldflags=-s -o "$ROOT/app/relay" ./relay)
API=$(sed -n 's/^const API = \([0-9]*\)$/\1/p' gate/main.go)
[ -n "$API" ] || fail "no API version in gate/main.go"

unzip -q gallery/demo.zip -d "$WORK/zip"
mv "$WORK/zip/monbooru.db" "$ROOT/data/default/monbooru.db"
mv "$WORK/zip/gallery/"* "$ROOT/gallery/"
DROPPED=0
if [ -f gallery/drop.txt ]; then
    while IFS= read -r name; do
        [ -n "$name" ] || continue
        case "$name" in /*|*..*) fail "drop.txt names a path outside the gallery: $name" ;; esac
        [ -f "$ROOT/gallery/$name" ] || fail "drop.txt names $name, which the gallery does not hold"
        rm -f "$ROOT/gallery/$name"
        DROPPED=$((DROPPED + 1))
    done < gallery/drop.txt
fi
cp build/theme.css "$ROOT/config/themes/demo/theme.css"
cat > "$ROOT/config/monbooru.toml" <<'EOF'
default_gallery = "default"
setup_done = true

[[galleries]]
name = "default"
gallery_path = "/gallery"

[server]
bind_address = "127.0.0.1:8455"
base_url = "https://demo.monbooru.com"
theme = "demo"

[paths]
data_path = "/data"
model_path = "/models"

[gallery]
watch_enabled = false

[log]
level = "warn"

[schedule]
mode = "off"
EOF
PTR=off
cat > "$ROOT/mldata/monloader.toml" <<'EOF'
setup_done = true

[server]
bind_address = "127.0.0.1:8456"
base_url = "http://127.0.0.1:8456"

[monbooru]
api_url = "http://127.0.0.1:8455"

[log]
level = "warn"
EOF
mkdir -p "$ROOT/mldata/registry"
curl -fsSL -o "$ROOT/mldata/registry/registry.tar.gz" https://codeload.github.com/monbooru/registry/tar.gz/refs/heads/main
printf '{"version": "%s"}\n' "$ML_TAG" > "$ROOT/mldata/registry/meta.json"
if [ -f gallery/ptr.sqlite ]; then
    mkdir -p "$ROOT/mldata/ptr"
    cp gallery/ptr.sqlite "$ROOT/mldata/ptr/ptr.sqlite"
    printf '\n[ptr]\nenabled = true\npaused = true\ndata_path = "/mldata/ptr"\n' >> "$ROOT/mldata/monloader.toml"
    PTR=on
fi
EXPECT=$(( $(unzip -Z1 gallery/demo.zip | grep -c '^gallery/.*[^/]$') - DROPPED ))

cat > "$WORK/inside.sh" <<'EOF'
set -eu
U=http://127.0.0.1:8455
M=http://127.0.0.1:8456
/app/monbooru -desktop=false -config /config/monbooru.toml > /tmp/monbooru.log 2>&1 &
MB=$!
/app/monloader -desktop=false -config /mldata/monloader.toml > /tmp/monloader.log 2>&1 &
ML=$!
stop() { kill "$MB" "$ML" 2>/dev/null || true; wait "$MB" "$ML" 2>/dev/null || true; }
die() { echo "template.sh: $1" >&2; tail -n 20 /tmp/monbooru.log /tmp/monloader.log >&2; stop; exit 1; }
up() { i=0; until curl -fs -o /dev/null "$1/health"; do i=$((i + 1)); [ $i -lt 200 ] || die "$1 did not start"; sleep 0.1; done; }
up $U
up $M
h() { curl -fs -H 'Sec-Fetch-Site: same-origin' -H 'HX-Request: true' -H 'Host: demo.monbooru.com' "$@"; }
settle() {
    sleep 1
    i=0
    while h "$U/internal/job/status" | grep -q job-running; do
        i=$((i + 1)); [ $i -lt 600 ] || die "a job did not finish"
        sleep 1
    done
}
h -X POST "$U/internal/sync" -o /dev/null || die "sync refused"; settle
[ "$DROPPED" -eq 0 ] || { h -X POST "$U/settings/maintenance/prune-missing" -o /dev/null || die "prune refused"; settle; }
h -X POST "$U/settings/maintenance/rebuild-thumbnails" -o /dev/null || die "thumbnails refused"; settle
h -X POST "$U/relations/find-pairs" -o /dev/null || die "find-pairs refused"; settle
h -X POST "$U/settings/maintenance/vacuum-db" -o /dev/null || die "vacuum refused"; settle
h -X POST "$U/internal/job/dismiss" -o /dev/null || true
curl -fs -H 'Sec-Fetch-Site: same-origin' -H 'HX-Request: true' -X POST -o /dev/null "$M/settings/monbooru/pair/connect" || die "monloader did not ask to pair"
sleep 1
APPROVE=$(h "$U/internal/plugins/pairing?paired=0&pair=" | grep -oE '/settings/plugins/pair/[^"]*/approve' | head -n 1)
[ -n "$APPROVE" ] || die "monbooru shows no pairing request from monloader"
h -X POST -o /dev/null "$U$APPROVE" || die "approval refused"
sleep 2
curl -fs -H 'Sec-Fetch-Site: same-origin' -H 'HX-Request: true' -X POST -o /dev/null "$M/settings/monbooru/pair/poll" || die "monloader did not finish pairing"
i=0
until h "$U/internal/monloader-status" | grep -q 'data-conn="ok"'; do
    i=$((i + 1)); [ $i -lt 60 ] || die "monbooru does not see monloader after pairing"
    sleep 1
done
h "$U/theme.css" | grep -q 'inbox-upload' || die "the demo theme is not served"
h "$U/relations/session" > /tmp/session.html || die "no relations session"
PAIRS=$(sed -n 's/.*<strong>\([0-9]*\)<\/strong> pairs\{0,1\} remaining.*/\1/p' /tmp/session.html | head -n 1)
IMAGES=$(h "$U/internal/footer-counts" | sed "s/<[^>]*>/ /g" | grep -oE "[0-9]+ img" | grep -oE "[0-9]+" | head -n 1)
stop
printf '%s %s\n' "${IMAGES:-0}" "${PAIRS:-0}" > /tmp/counts
EOF

bwrap --unshare-all --die-with-parent --clearenv \
    --ro-bind /usr /usr --ro-bind-try /nix /nix --ro-bind-try /etc/ssl /etc/ssl \
    --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
    --proc /proc --dev /dev --tmpfs /tmp \
    --ro-bind "$ROOT/app" /app --bind "$ROOT/gallery" /gallery --bind "$ROOT/data" /data \
    --bind "$ROOT/config" /config --bind "$ROOT/mldata" /mldata --bind "$ROOT/models" /models \
    --ro-bind "$WORK/inside.sh" /inside.sh --bind "$WORK" /work \
    --setenv PATH "$PATH:/app" --setenv DROPPED "$DROPPED" --setenv HOME /tmp \
    sh -c 'sh /inside.sh && cp /tmp/counts /work/counts'
read -r IMAGES PAIRS < "$WORK/counts"
[ "$IMAGES" -eq "$EXPECT" ] || fail "the template holds $IMAGES images, the gallery $EXPECT"
[ "$PAIRS" -ge 2 ] || [ "$DROPPED" -gt 0 ] || fail "the relations session holds $PAIRS pairs, 2 expected"
rm -f "$ROOT"/mldata/*.log "$ROOT"/config/*.log
leak=$(grep -rlaE '/tmp/|/home/' "$ROOT/data" "$ROOT/config" "$ROOT/mldata" || true)
[ -z "$leak" ] || fail "local paths left in the template: $leak"

python3 build/routes.py "$MB_TAG" > "$WORK/routes.txt"
(cd gate && go run . -classify) < "$WORK/routes.txt" > "$WORK/opened.txt"
python3 - "$ROOT/manifest.json" "$MB_TAG" "$ML_TAG" "$API" "$IMAGES" "$PAIRS" "$DROPPED" "$PTR" "$ARCH" "$WORK/opened.txt" "$(git -C "$REPO" rev-parse HEAD 2>/dev/null || echo unknown)" <<'EOF'
import json, sys, time
out, mb, ml, api, images, pairs, dropped, ptr, arch, opened, rev = sys.argv[1:]
json.dump({"api": int(api), "arch": arch, "built": int(time.time()), "monbooru": mb, "monloader": ml, "images": int(images),
           "pairs": int(pairs), "dropped": int(dropped), "ptr": ptr == "on", "source": rev,
           "opened": [l.strip() for l in open(opened) if l.strip()]}, open(out, "w"), indent=1)
EOF
cp "$ROOT/manifest.json" "$OUT/manifest.json"
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$(date +%s)" -C "$ROOT" -cf - . | zstd -q -19 -T0 -o "$OUT/template.tar.zst" -f
echo "template.sh: $IMAGES images, $PAIRS pairs, PTR $PTR, in $OUT/template.tar.zst"
