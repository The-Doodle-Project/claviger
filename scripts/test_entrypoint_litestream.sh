#!/bin/sh
# Checks entrypoint.sh's Litestream restore: a restore that fails must stop the
# start (an empty identity provider would replicate over the good copy), a
# missing replica must not, and an explicit variable may start empty anyway.
#
# Needs only a POSIX sh. Usage: scripts/test_entrypoint_litestream.sh

set -u
ROOT=$(cd "$(dirname "$0")/.." && pwd)
SH=${TEST_SH:-dash}
command -v "$SH" >/dev/null 2>&1 || SH="sh"
WORK=$(mktemp -d "${TMPDIR:-/tmp}/pb-litestream.XXXXXX")
trap 'rm -rf "$WORK"' EXIT
FAILS=0

mkdir "$WORK/bin"
cat > "$WORK/bin/litestream" <<'FAKE'
#!/bin/sh
# fake litestream: "restore" exits with FAKE_RESTORE_<file>, "replicate" returns
[ "$1" = restore ] || exit 0
for last in "$@"; do :; done
case "$last" in
    */data.db) exit "${FAKE_RESTORE_DATA:-0}" ;;
    *) exit "${FAKE_RESTORE_AUX:-0}" ;;
esac
FAKE
cat > "$WORK/bin/claviger" <<'FAKE'
#!/bin/sh
echo "$*" >> "$PB_ARGS_LOG"
exit 0
FAKE
chmod +x "$WORK/bin/litestream" "$WORK/bin/claviger"

fail() { echo "  FAIL: $*"; FAILS=$((FAILS + 1)); }
pass() { echo "  ok:   $*"; }

# run_entry LABEL [VAR=VAL ...]
run_entry() {
    label=$1
    shift
    : > "$WORK/args.$label"
    env -u PB_ENCRYPTION_KEY -u LITESTREAM_ALLOW_EMPTY PATH="$WORK/bin:$PATH" \
        PB_DATA_DIR="$WORK/data.$label" PB_BIN="$WORK/bin/claviger" PB_ARGS_LOG="$WORK/args.$label" \
        PB_INSTANCE_ID=ls-test PB_HANDOVER_TIMEOUT=0 OTEL_EXPORTER_OTLP_ENDPOINT= PB_ADMIN_EMAIL= \
        LITESTREAM_REPLICA_URL=s3://bucket/path "$@" \
        "$SH" "$ROOT/entrypoint.sh" > "$WORK/out.$label" 2>&1
    echo $? > "$WORK/rc.$label"
}

served() { grep -q '^serve' "$WORK/args.$1"; }

echo "L1: the restore of data.db fails -> no serve, non-zero exit"
run_entry broken FAKE_RESTORE_DATA=1
if [ "$(cat "$WORK/rc.broken")" -ne 0 ] && ! served broken; then pass "refused to start"; else fail "rc=$(cat "$WORK/rc.broken") args: $(cat "$WORK/args.broken") out: $(cat "$WORK/out.broken")"; fi
if grep -q LITESTREAM_ALLOW_EMPTY "$WORK/out.broken"; then pass "the message names the override"; else fail "out: $(cat "$WORK/out.broken")"; fi

echo "L2: nothing to restore (litestream exits 0) -> serves"
run_entry none
if served none; then pass "serves"; else fail "out: $(cat "$WORK/out.none")"; fi

echo "L3: only auxiliary.db fails -> serves"
run_entry aux FAKE_RESTORE_AUX=1
if served aux; then pass "serves"; else fail "out: $(cat "$WORK/out.aux")"; fi

echo "L4: LITESTREAM_ALLOW_EMPTY=true -> serves although the restore failed"
run_entry allow FAKE_RESTORE_DATA=1 LITESTREAM_ALLOW_EMPTY=true
if served allow; then pass "serves"; else fail "out: $(cat "$WORK/out.allow")"; fi

[ "$FAILS" -eq 0 ] || { echo "$FAILS check(s) failed"; exit 1; }
echo "all checks passed"
