#!/bin/bash
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
APP=$ROOT/dist/TailBox.app
STUB=/tmp/tailbox-stub
POKE=$ROOT/dist/build/poke

fail() { echo "FAIL $*"; exit 1; }
pass() { echo "ok   $*"; }
engine() { pgrep -f "$APP/Contents/Resources/tailbox" || true; }
shellpid() { pgrep -f "$APP/Contents/MacOS/TailBox" || true; }
apptype() { lsappinfo info -only ApplicationType io.github.yoonsoli.tailbox | cut -d'"' -f4; }
launch() {
  open "$APP"
  for _ in $(seq 50); do [[ -n $(engine) ]] && grep -q "pid $(engine)" "$STUB/stub.log" 2>/dev/null && break; sleep 0.2; done
  sleep 2
}

pkill -f "$APP/Contents/MacOS/TailBox" || true
STUB_ENGINE=1 DEBUG=1 "$ROOT/scripts/build.sh" >/dev/null
swiftc -O "$ROOT/macos/dev/poke.swift" -o "$POKE"
[[ $(lipo -archs "$APP/Contents/MacOS/TailBox") == "x86_64 arm64" ]] || fail "shell is not universal"
pass "shell archs: x86_64 arm64"

rm -f "$STUB/stub.log"
launch
[[ -n $(engine) ]] || fail "engine not started"
[[ $(apptype) == Foreground ]] || fail "app not regular on launch"
pass "launch starts engine (pid $(engine)), app is regular"

for i in 1 2 3 4 5; do echo "$i" >"$STUB/연구자료/burst$i.txt"; sleep 0.05; done
echo x >"$STUB/Photos/one.jpg"
echo y >"$STUB/Photos/.tailbox/tmp/ignored.tbpart"
sleep 1.5
[[ $(grep -c "KICK d1" "$STUB/stub.log") == 1 ]] || fail "expected one debounced kick for d1: $(grep KICK "$STUB/stub.log")"
[[ $(grep -c "KICK d2" "$STUB/stub.log") == 1 ]] || fail "expected one kick for d2 (.tailbox ignored): $(grep KICK "$STUB/stub.log")"
grep -q "KICK d1" ~/Library/Logs/TailBox/engine.log || fail "engine stderr not forwarded to engine.log"
pass "FSEvents: 5 writes -> 1 kick d1, 1 kick d2, .tailbox ignored, stderr in engine.log"

"$POKE" close; sleep 1
[[ $(apptype) == UIElement && -n $(shellpid) && -n $(engine) ]] || fail "close should keep app alive as accessory"
pass "close window: app stays running as accessory"

"$POKE" "item:모두 일시정지"; sleep 1
[[ $(grep -c 'PATCH d. {"paused": true}' "$STUB/stub.log") == 2 ]] || fail "pause all did not PATCH both drives"
"$POKE" "item:모두 재개"; sleep 1
pass "pause all / resume all PATCH every drive"

"$POKE" "item:TailBox 열기"; sleep 1
[[ $(apptype) == Foreground ]] || fail "reopen should restore regular policy"
pass "open from menu: app is regular again"

E=$(engine)
"$POKE" quit; sleep 2
[[ -z $(shellpid) && -z $(engine) ]] || fail "quit left processes behind"
grep -q "stdin EOF" "$STUB/stub.log" || fail "engine did not see stdin EOF"
pass "quit: shell exits, engine $E exits on stdin EOF"

launch
E=$(engine)
pkill -9 -f "$APP/Contents/MacOS/TailBox"; sleep 1.5
[[ -z $(engine) ]] || fail "engine survived SIGKILL of the shell"
pass "SIGKILL of shell: engine $E exits on stdin EOF"
