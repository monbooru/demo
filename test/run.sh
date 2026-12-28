#!/bin/sh
set -eu
[ $# -eq 1 ] || { echo "usage: test/run.sh TEMPLATE.tar.zst" >&2; exit 2; }
cd "$(dirname "$0")/.."
WORK=$(mktemp -d "${TMPDIR:-/tmp}/demo-test.XXXXXX")
export DEMO_BASE="$WORK/base" DEMO_RUN="$WORK/run"
mkdir -p "$DEMO_BASE" "$DEMO_RUN"
zstd -dc "$1" | tar -xf - -C "$DEMO_BASE"
PORT=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
(cd gate && CGO_ENABLED=0 go build -o "$WORK/gate" .)
"$WORK/gate" -listen "tcp:127.0.0.1:$PORT" -slots 3 -secure=false \
    -host "localhost:$PORT" -sock "$DEMO_RUN/%02d/s/app.sock" \
    -start-cmd "sh test/slot.sh start %d" -stop-cmd "sh test/slot.sh stop %d" \
    -closed-file "$WORK/closed" -version-file "$DEMO_BASE/manifest.json" > "$WORK/gate.log" 2>&1 &
GATE=$!
cleanup() {
    kill "$GATE" 2>/dev/null || true
    for i in 1 2 3; do sh test/slot.sh stop $i; done
    rm -rf -- "${WORK:?}"
}
trap cleanup EXIT INT TERM
i=0
until curl -fs -o /dev/null "http://127.0.0.1:$PORT/.demo/status.json" -H "Host: localhost:$PORT"; do
    i=$((i + 1)); [ $i -lt 100 ] || { cat "$WORK/gate.log" >&2; exit 1; }
    sleep 0.1
done
status=0
read -r PTR PAIRS DROPPED <<EOF
$(python3 -c 'import json,sys; m=json.load(open(sys.argv[1])); print("on" if m["ptr"] else "off", m["pairs"], m.get("dropped", 0))' "$DEMO_BASE/manifest.json")
EOF
START="http://localhost:$PORT/" SHOTS="${SHOTS:-}" PTR="$PTR" PAIRS="$PAIRS" DROPPED="$DROPPED" node test/browser.mjs || status=$?
[ $status -eq 0 ] || { tail -n 20 "$WORK/gate.log" >&2; tail -n 20 "$DEMO_RUN"/*/log >&2 2>/dev/null || true; }
exit $status
