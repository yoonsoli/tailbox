#!/bin/bash
#   VIA=mltk scripts/e2e-public.sh
# Turns the public link on with a throwaway folder, config and password, checks
# it through the Funnel ingress, then proves the node's other serve and funnel
# entries are byte-for-byte what they were. VIA is an ssh host that is not on
# the tailnet; it supplies the ingress address and the outside view.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
VIA=${VIA:-mltk}
PORT=${PORT:-10444}
TS=$(command -v tailscale || echo /Applications/Tailscale.app/Contents/MacOS/Tailscale)
WORK=$(mktemp -d /tmp/tailbox-pub.XXXX)
CFG=$WORK/cfg
SHARED=$WORK/shared
JAR=$WORK/cookies
PASSWORD=$(openssl rand -hex 12)
mkdir -p "$CFG" "$SHARED/보고서"
head -c 3000000 /dev/urandom >"$SHARED/보고서/큰 파일.bin"
echo hello >"$SHARED/읽어주세요.txt"

pass() { printf 'ok    %s\n' "$1"; }
fail() { printf 'FAIL  %s\n' "$1"; tail -20 "$CFG/err" 2>/dev/null || true; exit 1; }
serve_json() { "$TS" serve status --json | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin), sort_keys=True, indent=1))'; }

(cd "$ROOT/core" && go build -o "$WORK/tailbox" ./cmd/tailbox)
serve_json >"$WORK/serve-before.json"

FIFO=$WORK/stdin
mkfifo "$FIFO"
TAILBOX_CONFIG_DIR=$CFG "$WORK/tailbox" app --listen 127.0.0.1:0 <"$FIFO" >"$CFG/out" 2>"$CFG/err" &
ENGINE=$!
exec 7>"$FIFO"
STOPPED=
stop_engine() {
  [[ -n $STOPPED ]] && return
  STOPPED=1
  exec 7>&-
  wait "$ENGINE" 2>/dev/null || true
}
cleanup() {
  stop_engine
  serve_json >"$WORK/serve-after.json"
  if ! cmp -s "$WORK/serve-before.json" "$WORK/serve-after.json"; then
    echo "FAIL  serve config differs from before; diff follows. Evidence kept in $WORK"
    diff "$WORK/serve-before.json" "$WORK/serve-after.json" || true
    exit 1
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT

for _ in $(seq 1 50); do grep -q TAILBOX_READY "$CFG/out" 2>/dev/null && break; sleep 0.1; done
URL=$(awk '/TAILBOX_READY/{print $2}' "$CFG/out")
BASE=${URL%%/\?*}
TOKEN=${URL##*t=}
api() { curl -sf -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' "$@"; }
field() { python3 -c "import json,sys; d=json.load(sys.stdin); print(d$1)"; }

api -X POST "$BASE/api/share" -d "{\"enabled\":true,\"folder\":\"$SHARED\",\"port\":$PORT,\"allowUsers\":[],\"public\":{\"enabled\":true,\"password\":\"$PASSWORD\"}}" >/dev/null ||
  fail "enable share with public link"
STATUS=$(api "$BASE/api/status")
PUB=$(field "['share']['publicUrl']" <<<"$STATUS")
[[ $PUB == https://*/tailbox/ ]] || fail "status has no public URL: $(field "['share']" <<<"$STATUS")"
pass "public link on: $PUB"
api "$BASE/api/share" | grep -qi 'hash' && fail "GET /api/share leaks the password hash"
pass "GET /api/share returns no hash"
grep -q "$PASSWORD" "$CFG/config.json" && fail "config.json stores the plain password"
pass "config.json holds no plain password"

HOSTPORT=${PUB#https://}; HOSTPORT=${HOSTPORT%%/*}
H=${HOSTPORT%%:*}
PPORT=443; [[ $HOSTPORT == *:* ]] && PPORT=${HOSTPORT##*:}

python3 - "$WORK/serve-before.json" "$H" "$PORT" "$PPORT" <<'PY' <(serve_json) || fail "another serve or funnel entry changed while the link was on"
import json, sys
before = json.load(open(sys.argv[1])); host, port, pport = sys.argv[2:5]
now = json.load(open(sys.argv[5]))
ours = now["Web"][f"{host}:{pport}"]["Handlers"].pop("/tailbox")
assert ours["Proxy"].startswith("http://127.0.0.1:"), ours
if not now["Web"][f"{host}:{pport}"]["Handlers"]:
    del now["Web"][f"{host}:{pport}"]; del now["TCP"][pport]; now.get("AllowFunnel", {}).pop(f"{host}:{pport}", None)
del now["Web"][f"{host}:{port}"]; del now["TCP"][port]
assert now == before, "serve config changed outside TailBox's own entries"
PY
pass "only TailBox's own mounts were added (public port $PPORT, tailnet port $PORT)"

INGRESS=$(ssh -o BatchMode=yes -o ConnectTimeout=10 "$VIA" "curl -s -o /dev/null -m 20 -w '%{remote_ip}' '${PUB}api/whoami'")
[[ -n $INGRESS ]] || fail "could not learn the Funnel ingress address through $VIA"
python3 -c 'import ipaddress,sys; assert ipaddress.ip_address(sys.argv[1]) not in ipaddress.ip_network("100.64.0.0/10")' "$INGRESS" || fail "ingress $INGRESS is a tailnet address"
pass "$VIA resolves the link to public ingress $INGRESS, outside the tailnet range"
pub() { curl -s -m 60 --resolve "$H:$PPORT:$INGRESS" "$@"; }
code() { pub -o /dev/null -w '%{http_code}' "$@"; }
enc() { python3 -c 'import sys,urllib.parse; print(urllib.parse.quote(sys.argv[1]))' "$1"; }

[[ $(ssh -o BatchMode=yes "$VIA" "curl -s -m 20 '${PUB}api/whoami'" | field "['mode']") == login ]] || fail "outside view is not the login screen"
pass "a machine without Tailscale ($VIA) gets the login screen"
[[ $(code "${PUB}api/v1/list?path=") == 401 ]] || fail "list without login is not 401"
pass "list without login is refused (401)"
OWNER=$("$TS" status --json | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d["User"][str(d["Self"]["UserID"])]["LoginName"])')
[[ $(code -H "Tailscale-User-Login: $OWNER" "${PUB}api/v1/list?path=") == 401 ]] || fail "forged identity header was accepted"
pass "forged Tailscale-User-Login header is refused (401)"
[[ $(code -X POST -H 'Content-Type: application/json' -d '{"password":"wrong-password"}' "${PUB}api/login") == 401 ]] || fail "wrong password is not 401"
pass "wrong password is refused (401)"

HTML=$(pub "${PUB%/}")
grep -q '<base href="/tailbox/"' <<<"$HTML" || fail "index.html has no base tag for the mount"
ASSET=$(grep -o 'assets/index-[^"]*\.js' <<<"$HTML" | head -1)
[[ $(code "${PUB}${ASSET}") == 200 ]] || fail "asset $ASSET does not load under the mount"
pass "page and assets load under /tailbox, with or without the trailing slash"

[[ $(code -c "$JAR" -X POST -H 'Content-Type: application/json' -d "{\"password\":\"$PASSWORD\"}" "${PUB}api/login") == 200 ]] || fail "right password did not log in"
grep -q 'tailbox_session' "$JAR" || fail "login set no session cookie"
awk '/tailbox_session/{ if ($3 != "/tailbox/" || $4 != "TRUE" || $1 !~ /^#HttpOnly_/) exit 1 }' "$JAR" || fail "cookie is not HttpOnly, Secure, Path=/tailbox/: $(grep tailbox_session "$JAR")"
pass "right password logs in; cookie is HttpOnly, Secure, Path=/tailbox/"
WHO=$(pub -b "$JAR" "${PUB}api/whoami")
[[ $(field "['mode']" <<<"$WHO") == files && $(field "['readOnly']" <<<"$WHO") == True ]] || fail "whoami after login: $WHO"
pub -b "$JAR" "${PUB}api/v1/list?path=" | grep -q '읽어주세요.txt' || fail "list after login misses the file"
pass "after login the folder lists, read-only"
WANT=$(shasum -a 256 <"$SHARED/보고서/큰 파일.bin")
GOT=$(pub -b "$JAR" "${PUB}api/v1/file?path=$(enc '보고서/큰 파일.bin')&dl=1" | shasum -a 256)
[[ $WANT == "$GOT" ]] || fail "downloaded bytes differ"
pass "3 MB download through Funnel matches sha256"
[[ -f $SHARED/.tailbox/id ]] || fail "share folder was not initialized"
[[ $(code -b "$JAR" "${PUB}api/v1/file?path=.tailbox/id") != 200 && $(code -b "$JAR" "${PUB}api/v1/list?path=.tailbox") != 200 ]] || fail "the internal .tailbox folder is readable through the link"
pass "the internal .tailbox folder (trash, id) is not readable through the link"
[[ $(code -b "$JAR" -X PUT --data-binary hi -H "Origin: https://$HOSTPORT" "${PUB}api/v1/file?path=new.txt") == 403 ]] || fail "upload on the public link was not refused"
[[ ! -e $SHARED/new.txt ]] || fail "upload wrote a file"
[[ $(code -b "$JAR" -X POST -H "Origin: https://$HOSTPORT" "${PUB}api/v1/delete?path=$(enc '읽어주세요.txt')") == 403 && -e $SHARED/읽어주세요.txt ]] || fail "delete on the public link was not refused"
pass "upload and delete are refused (403) and the folder is unchanged"
[[ $(code -b "$JAR" -X POST -H "Origin: https://$HOSTPORT" "${PUB}api/logout") == 200 ]] || fail "logout failed"
[[ $(code -b "$JAR" "${PUB}api/v1/list?path=") == 401 ]] || fail "session survived logout"
pass "logout ends the session"

LAST=
for _ in 1 2 3 4 5 6; do LAST=$(code -X POST -H 'Content-Type: application/json' -d '{"password":"guess"}' "${PUB}api/login"); done
[[ $LAST == 429 ]] || fail "repeated wrong passwords were not rate limited (last code $LAST)"
pass "repeated wrong passwords are rate limited (429)"

stop_engine
[[ -z $(pub -D - -o /dev/null "${PUB}api/whoami" | grep -i '^x-tailbox') ]] || fail "link still answers after the engine stopped"
pass "link is dead once the engine stops"
