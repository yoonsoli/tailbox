#!/bin/bash
#   HOST=mltk REMOTE=/root/tailbox-e2e scripts/e2e-mltk.sh
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN=$ROOT/dist/TailBox.app/Contents/Resources/tailbox
HOST=${HOST:-mltk}
REMOTE=${REMOTE:-/root/tailbox-e2e}
LOCAL=$(mktemp -d /tmp/tailbox-e2e.XXXX)/drive
CFG=$(mktemp -d /tmp/tailbox-e2e-home.XXXX)
FIFO=$CFG/stdin
mkfifo "$FIFO"

ssh -o BatchMode=yes "$HOST" "rm -rf '$REMOTE'"
TAILBOX_CONFIG_DIR=$CFG "$BIN" app --listen 127.0.0.1:0 <"$FIFO" >"$CFG/out" 2>"$CFG/err" &
ENGINE=$!
exec 7>"$FIFO"
cleanup() {
  exec 7>&-
  wait "$ENGINE" 2>/dev/null || true
  ssh -o BatchMode=yes "$HOST" "rm -rf '$REMOTE'"
  ssh -o BatchMode=yes "$HOST" "pgrep -fa 'tailbox-[0-9].* serve'" || echo "      no helper left on server"
  rm -rf "$(dirname "$LOCAL")" "$CFG"
}
trap cleanup EXIT

for _ in $(seq 1 50); do grep -q TAILBOX_READY "$CFG/out" 2>/dev/null && break; sleep 0.1; done
URL=$(awk '/TAILBOX_READY/{print $2}' "$CFG/out")
BASE=${URL%%/\?*}
TOKEN=${URL##*t=}
api() { curl -sf -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' "$@"; }
pass() { printf 'ok    %s\n' "$1"; }
fail() { printf 'FAIL  %s\n' "$1"; tail -20 "$CFG/err"; exit 1; }
wait_for() {
  local secs=$1 what=$2 t0=$SECONDS; shift 2
  until "$@" >/dev/null 2>&1; do
    ((SECONDS - t0 < secs)) || fail "$what (waited ${secs}s)"
    sleep 0.25
  done
  pass "$what ($((SECONDS - t0))s)"
}
rexists() { ssh -o BatchMode=yes "$HOST" "test -e '$REMOTE/$1'"; }
rgone() { ssh -o BatchMode=yes "$HOST" "test ! -e '$REMOTE/$1'"; }

api "$BASE/api/discover" | python3 -c "import json,sys; d=json.load(sys.stdin); h=[x for x in d['sshHosts'] if x['alias']=='$HOST']; assert h, 'host not discovered'; print('      discovered', h[0]['alias'], h[0].get('peer'))"
api -X POST "$BASE/api/test" -d "{\"remote\":{\"kind\":\"ssh\",\"host\":\"$HOST\",\"path\":\"\"}}" |
  python3 -c "import json,sys; d=json.load(sys.stdin); print('      steps', [(s['id'], s['ok'], s.get('ms')) for s in d['steps']]); assert d['ok'], d.get('hint')"
pass "connection test"

ID=$(api -X POST "$BASE/api/drives" -d "{\"name\":\"e2e\",\"remote\":{\"kind\":\"ssh\",\"host\":\"$HOST\",\"path\":\"$REMOTE\"},\"local\":\"$LOCAL\"}" |
  python3 -c "import json,sys; print(json.load(sys.stdin)['id'])")
pass "drive created ($ID)"

state() { api "$BASE/api/status" | python3 -c "import json,sys; d=[x for x in json.load(sys.stdin)['drives'] if x['id']=='$ID'][0]; print(d['state'])"; }
is_idle() { [ "$(state)" = idle ]; }
wait_for 30 "drive reaches idle" is_idle

ssh -o BatchMode=yes "$HOST" "mkdir -p '$REMOTE/서버에서' && echo hello > '$REMOTE/서버에서/만든파일.txt'"
wait_for 10 "server file appears locally" test -f "$LOCAL/서버에서/만든파일.txt"

NFD=$(python3 -c "import unicodedata; print(unicodedata.normalize('NFD', '맥에서 만든 보고서.txt'))")
echo "draft" >"$LOCAL/$NFD"
wait_for 20 "local NFD Korean file appears on server as NFC" rexists "맥에서 만든 보고서.txt"

mkdir -p "$LOCAL/data"
head -c 8388608 /dev/urandom >"$LOCAL/data/weights.bin"
wait_for 20 "8 MiB local file uploaded" rexists "data/weights.bin"
LOCAL_SUM=$(shasum -a 256 "$LOCAL/data/weights.bin" | cut -c1-64)
REMOTE_SUM=$(ssh -o BatchMode=yes "$HOST" "sha256sum '$REMOTE/data/weights.bin'" | cut -c1-64)
[[ $LOCAL_SUM == "$REMOTE_SUM" ]] && pass "sha256 matches" || fail "sha256 differs"

mv "$LOCAL/data" "$LOCAL/data-renamed"
wait_for 20 "folder rename reaches server" rexists "data-renamed/weights.bin"
rgone "data" && pass "old folder name gone on server" || fail "old folder still on server"
grep -q "weights.bin" <(api "$BASE/api/log?after=0" | python3 -c "import json,sys; [print(l['msg']) for l in json.load(sys.stdin)['lines'] if 'data-renamed' in l['msg']]") && echo "      log: $(api "$BASE/api/log?after=0" | python3 -c "import json,sys; print([l['msg'] for l in json.load(sys.stdin)['lines'] if 'data-renamed' in l['msg']][-1])")" || true

rm "$LOCAL/서버에서/만든파일.txt"
wait_for 20 "local delete reaches server" rgone "서버에서/만든파일.txt"
ssh -o BatchMode=yes "$HOST" "ls '$REMOTE/.tailbox/trash/'*/서버에서/만든파일.txt" >/dev/null && pass "deleted file kept in server trash" || fail "not in server trash"

api -X DELETE "$BASE/api/drives/$ID" >/dev/null
[[ -f "$LOCAL/맥에서 만든 보고서.txt" || -f "$LOCAL/$NFD" ]] && pass "removing the drive kept local files" || fail "local files gone after removing drive"
echo "all checks passed"
