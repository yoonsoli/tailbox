package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tailbox/internal/platform"
	"tailbox/internal/tailscale"
)

const sshConfig = `
# comment
Host mltk
    Hostname 100.64.0.10
    Port 2222
    User root
    ServerAliveInterval 60
    IdentityFile ~/.ssh/mltk
    #ProxyCommand ssh -W %h:%p other

Host *.corp !bastion
    User nobody

Host gpu1 gpu2
  HostName=gpu.example.org
  User = alice
  Port 2200
  Port 9999

Host laptop
  HostName macbookpro.tail0000.ts.net.

Match host foo
  User matched

Host *
  User everyone
`

func TestParseSSHConfig(t *testing.T) {
	hosts := ParseSSHConfig(strings.NewReader(sshConfig))
	got := map[string]SSHHost{}
	for _, h := range hosts {
		got[h.Alias] = h
	}
	if len(hosts) != 4 {
		t.Fatalf("want mltk, gpu1, gpu2, laptop; got %+v", hosts)
	}
	m := got["mltk"]
	if m.HostName != "100.64.0.10" || m.Port != 2222 || m.User != "root" || m.IdentityFile != "~/.ssh/mltk" {
		t.Fatalf("mltk: %+v", m)
	}
	g := got["gpu2"]
	if g.HostName != "gpu.example.org" || g.User != "alice" || g.Port != 2200 {
		t.Fatalf("gpu2 (first value wins, key=value form): %+v", g)
	}
	if got["laptop"].Port != 22 || got["laptop"].User == "" {
		t.Fatalf("defaults: %+v", got["laptop"])
	}
	peers := []tailscale.Peer{
		{Name: "lab-server", DNSName: "lab-server.other.ts.net", IP: "100.64.0.10"},
		{Name: "macbookpro", DNSName: "macbookpro.tail0000.ts.net", IP: "100.84.1.2", Online: true},
	}
	if p := matchPeer(m.HostName, peers); p == nil || p.Name != "lab-server" {
		t.Fatalf("match by IP: %+v", p)
	}
	if p := matchPeer(got["laptop"].HostName, peers); p == nil || p.Name != "macbookpro" {
		t.Fatalf("match by MagicDNS name: %+v", p)
	}
	if p := matchPeer("gpu.example.org", peers); p != nil {
		t.Fatalf("no match expected: %+v", p)
	}
}

func TestVerdictNamesTheLimiter(t *testing.T) {
	for _, c := range []struct {
		r    SpeedResult
		want string
	}{
		{SpeedResult{DownMBps: 11.4, UpMBps: 11.1, RTTms: 2, Path: "direct", Kind: "ssh"}, "서버 회선이 약 100Mbps"},
		{SpeedResult{DownMBps: 11.4, UpMBps: 11.1, RTTms: 2, Path: "direct", Kind: "tailscale"}, "상대 컴퓨터 회선이 약 100Mbps"},
		{SpeedResult{DownMBps: 3, UpMBps: 3, RTTms: 40, Path: "relay", Kind: "ssh"}, "릴레이(DERP)"},
		{SpeedResult{DownMBps: 60, UpMBps: 8, RTTms: 3, Path: "direct"}, platform.ThisComputer + " 쪽 업로드"},
		{SpeedResult{DownMBps: 110, UpMBps: 105, RTTms: 1, Path: "direct"}, "1Gbps급"},
		{SpeedResult{DownMBps: 4, UpMBps: 4, RTTms: 120, Path: "direct"}, "왕복 지연"},
	} {
		if v := Verdict(c.r); !strings.Contains(v, c.want) {
			t.Errorf("Verdict(%+v) = %q, want it to mention %q", c.r, v, c.want)
		}
	}
}

func TestWithin(t *testing.T) {
	for _, c := range []struct {
		p, root string
		want    bool
	}{
		{"/a/b", "/a", true}, {"/a", "/a", true}, {"/ab", "/a", false}, {"/", "/a", false}, {"/a/../b", "/a", false},
	} {
		if within(c.p, c.root) != c.want {
			t.Errorf("within(%q, %q) != %v", c.p, c.root, c.want)
		}
	}
}

func TestOursOnlyClaimsTailBoxTargets(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("streamlit")) }))
	defer other.Close()
	tb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("X-TailBox", "1") }))
	defer tb.Close()
	record := filepath.Join(t.TempDir(), "share-serve.json")
	root := tailscale.Endpoint{Port: 10443, Mount: "/"}
	public := tailscale.Endpoint{Port: 8443, Mount: "/tailbox", Funnel: true}
	if ours(record, tailscale.Endpoint{Port: 443, Mount: "/"}, other.URL) {
		t.Fatal("a live non-TailBox service must never be claimed")
	}
	if !ours(record, root, tb.URL) {
		t.Fatal("a live TailBox server is ours")
	}
	const dead = "http://127.0.0.1:1"
	if ours(record, root, dead) {
		t.Fatal("a dead target we did not record is not ours")
	}
	remember(record, public, dead)
	if !ours(record, public, dead) || ours(record, tailscale.Endpoint{Port: 8443, Mount: "/"}, dead) || ours(record, root, dead) {
		t.Fatal("the recorded target is ours at its own port and mount only")
	}
	os.WriteFile(record, []byte(`{"10443":"`+dead+`"}`), 0o600)
	if !ours(record, root, dead) || ours(record, tailscale.Endpoint{Port: 10443, Mount: "/tailbox"}, dead) {
		t.Fatal("a record from before mounts means the root mount")
	}
}

func TestShareAPINeverReturnsThePasswordHash(t *testing.T) {
	dir := t.TempDir()
	e := &Engine{dir: dir, token: "t", log: newLogRing(10), drives: map[string]*drive{}}
	e.routes()
	post := func(body string) (int, string) {
		req := httptest.NewRequest("POST", "/api/share", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer t")
		w := httptest.NewRecorder()
		e.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	folderJSON, _ := json.Marshal(t.TempDir())
	folder := string(folderJSON)
	share := func(public string) string {
		return `{"enabled":true,"folder":` + folder + `,"allowUsers":[],"public":` + public + `}`
	}
	if code, b := post(share(`{"enabled":true,"password":"short"}`)); code != 400 {
		t.Fatalf("a password under 8 characters: %d %s", code, b)
	}
	if code, b := post(share(`{"enabled":true,"password":""}`)); code != 400 {
		t.Fatalf("public link with no password ever set: %d %s", code, b)
	}
	code, b := post(`{"enabled":false,"folder":` + folder + `,"public":{"enabled":true,"password":"correct horse"}}`)
	if code != 200 || !strings.Contains(b, `"public":{"enabled":false,"hasPassword":true}`) {
		t.Fatalf("share off keeps the public link off but stores the password: %d %s", code, b)
	}
	saved, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if !strings.Contains(string(saved), `"passwordHash": "pbkdf2-sha256$`) {
		t.Fatalf("config.json must hold the hash: %s", saved)
	}
	req := httptest.NewRequest("GET", "/api/share", nil)
	req.Header.Set("Authorization", "Bearer t")
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)
	for _, reply := range []string{b, w.Body.String()} {
		if strings.Contains(reply, "pbkdf2") || strings.Contains(reply, "passwordHash") || strings.Contains(reply, "correct horse") {
			t.Fatalf("the API leaked the password: %s", reply)
		}
	}
	if !strings.Contains(w.Body.String(), `"hasPassword":true`) {
		t.Fatalf("GET /api/share: %s", w.Body.String())
	}
}
