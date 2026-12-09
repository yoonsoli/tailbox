#!/usr/bin/python3
import http.server, json, os, sys, threading, time

TOKEN = "test"
ROOT = "/tmp/tailbox-stub"
DRIVES = [
    {"id": "d1", "name": "연구자료", "local": ROOT + "/연구자료", "state": "syncing"},
    {"id": "d2", "name": "Photos", "local": ROOT + "/Photos", "state": "idle"},
]
for d in DRIVES:
    os.makedirs(d["local"] + "/.tailbox/tmp", exist_ok=True)
logfile = open(ROOT + "/stub.log", "a", buffering=1)


def log(msg):
    line = f"{time.strftime('%H:%M:%S')} stub: {msg}"
    logfile.write(line + "\n")
    print(line, file=sys.stderr, flush=True)


PAGE = """<!doctype html><meta charset=utf-8><title>TailBox stub</title>
<style>
body{margin:0;font:14px -apple-system,system-ui;background:#f6f7f9;color:#1d2330}
header{padding:28px 24px 12px 88px;display:flex;align-items:center;gap:12px}
h1{font-size:18px;margin:0} main{padding:0 24px} li{margin:6px 0}
.card{background:#fff;border-radius:10px;padding:16px;box-shadow:0 1px 3px #0001;margin-bottom:12px}
</style>
<header><h1>TailBox (stub engine)</h1><span id=v></span></header>
<main>
<div class=card><b>드라이브</b><ul id=drives></ul></div>
<div class=card><input id=paste placeholder="붙여넣기 테스트" style="width:300px">
<a href="https://tailscale.com" target="_blank">target=_blank 링크</a> ·
<a href="https://example.com">외부 링크</a></div>
</main>
<script>
async function tick(){
  const s = await (await fetch('/api/status')).json();
  document.getElementById('drives').innerHTML = s.drives.map(d => `<li>${d.name} — ${d.state} — ${d.local}</li>`).join('');
}
tick(); setInterval(tick, 1000);
</script>"""


class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def authed(self):
        return (self.headers.get("Authorization") == "Bearer " + TOKEN
                or "tb=" + TOKEN in (self.headers.get("Cookie") or ""))

    def send(self, code, body, ctype="application/json", extra=()):
        data = body.encode() if isinstance(body, str) else body
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        for k, v in extra:
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == "/?t=" + TOKEN:
            return self.send(302, "", extra=[("Set-Cookie", f"tb={TOKEN}; HttpOnly; SameSite=Strict; Path=/"), ("Location", "/")])
        if not self.authed():
            log(f"401 {self.path}")
            return self.send(401, '{"error":"unauthorized"}')
        if self.path == "/":
            return self.send(200, PAGE, "text/html; charset=utf-8")
        if self.path == "/api/status":
            return self.send(200, json.dumps({"version": "stub", "drives": DRIVES}))
        if self.path == "/api/whoami":
            return self.send(200, '{"mode":"console","version":"stub"}')
        self.send(404, '{"error":"not found"}')

    def do_POST(self):
        if not self.authed():
            return self.send(401, '{"error":"unauthorized"}')
        parts = self.path.split("/")
        if len(parts) == 5 and parts[:3] == ["", "api", "drives"] and parts[4] == "sync":
            log(f"KICK {parts[3]}")
            return self.send(200, "{}")
        self.send(404, '{"error":"not found"}')

    def do_PATCH(self):
        if not self.authed():
            return self.send(401, '{"error":"unauthorized"}')
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
        d = next((d for d in DRIVES if self.path == "/api/drives/" + d["id"]), None)
        if not d:
            return self.send(404, '{"error":"not found"}')
        log(f"PATCH {d['id']} {json.dumps(body)}")
        if "paused" in body:
            d["state"] = "paused" if body["paused"] else "idle"
        if "state" in body:
            d["state"] = body["state"]
        self.send(200, json.dumps(d))


def wait_eof():
    sys.stdin.buffer.read()
    try:
        log("stdin EOF, exiting")  # stderr is a broken pipe if the shell was killed
    finally:
        os._exit(0)


srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), H)
threading.Thread(target=wait_eof, daemon=True).start()
log(f"pid {os.getpid()} args {sys.argv[1:]}")
print(f"TAILBOX_READY http://127.0.0.1:{srv.server_address[1]}/?t={TOKEN}", flush=True)
srv.serve_forever()
