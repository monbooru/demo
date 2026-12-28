#!/bin/sh
set -eu
: "${DEMO_BASE:?}" "${DEMO_RUN:?}"
n=$(printf '%02d' "$2")
dir="$DEMO_RUN/$n"
case "$1" in
start)
    mkdir -p "$dir/s"
    cp -a "$DEMO_BASE" "$dir/root"
    setsid bwrap --unshare-all --clearenv \
        --ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
        --proc /proc --dev /dev --tmpfs /tmp \
        --ro-bind "$dir/root/app" /app --bind "$dir/root/gallery" /gallery --bind "$dir/root/data" /data \
        --bind "$dir/root/config" /config --bind "$dir/root/mldata" /mldata --bind "$dir/root/models" /models \
        --bind "$dir/s" /run/demo --setenv HOME /tmp --setenv PATH /app:/usr/bin \
        /app/relay /run/demo/app.sock /config/monbooru.toml /mldata/monloader.toml > "$dir/log" 2>&1 &
    echo $! > "$dir/pid"
    ;;
stop)
    if [ -f "$dir/pid" ]; then
        pg=$(cat "$dir/pid")
        /bin/kill -s TERM -- "-$pg" 2>/dev/null || true
        sleep 0.3
        /bin/kill -s KILL -- "-$pg" 2>/dev/null || true
    fi
    if [ -d "$dir" ]; then rm -rf -- "${DEMO_RUN:?}/$n"; fi
    ;;
esac
