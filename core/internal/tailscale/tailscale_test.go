package tailscale

import (
	"os"
	"reflect"
	"testing"
	"time"
)

func TestParseStatus(t *testing.T) {
	b, err := os.ReadFile("testdata/status.json")
	if err != nil {
		t.Fatal(err)
	}
	st, err := parseStatus(b, time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !st.Running || st.Self.Name != "my-imac" || st.Self.DNSName != "my-imac.tail0000.ts.net" ||
		st.Self.IP != "100.114.1.1" || st.Self.User != "me@example.com" {
		t.Fatalf("self: %+v", st.Self)
	}
	if len(st.Peers) != 2 {
		t.Fatalf("funnel ingress nodes must be dropped: %+v", st.Peers)
	}
	d := st.Peers[0]
	if d.Name != "lab-server" || d.IP != "100.64.0.10" || d.OS != "linux" || d.Online || d.User != "lab@example.com" {
		t.Fatalf("shared-in peer: %+v", d)
	}
	recent, _ := parseStatus(b, time.Date(2026, 11, 8, 8, 0, 0, 0, time.UTC))
	if !recent.Peers[0].Online {
		t.Fatal("a recent WireGuard handshake must count as online")
	}
	if !st.Self.Funnel || !reflect.DeepEqual(st.Self.FunnelPorts, []int{443, 8443, 10000}) {
		t.Fatalf("funnel caps: %v %v", st.Self.Funnel, st.Self.FunnelPorts)
	}
	bare, err := parseStatus([]byte(`{"BackendState":"Running","Self":{"DNSName":"x.ts.net.","CapMap":{"https":null}}}`), time.Now())
	if err != nil || bare.Self.Funnel || !reflect.DeepEqual(bare.Self.FunnelPorts, []int{443, 8443, 10000}) {
		t.Fatalf("no funnel cap, default ports: %+v %v", bare.Self, err)
	}
}

func TestParseServeMountsAndFunnel(t *testing.T) {
	b, err := os.ReadFile("testdata/serve.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := parseServe(b)
	if err != nil {
		t.Fatal(err)
	}
	want := Serve{
		443:   {Mounts: map[string]string{"/": "http://127.0.0.1:8501"}},
		2222:  {TCP: true},
		8443:  {Funnel: true, Mounts: map[string]string{"/": "http://127.0.0.1:3000", "/docs/": "path:/Users/me/docs/", "/tailbox": "http://127.0.0.1:52011"}},
		10000: {Funnel: true, Mounts: map[string]string{"/": "http://localhost:3033"}},
	}
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("serve status:\n got %+v\nwant %+v", s, want)
	}
	if s, err := parseServe(nil); err != nil || len(s) != 0 {
		t.Fatalf("empty serve status: %v %v", s, err)
	}
}

func TestPickFunnel(t *testing.T) {
	const ours = "http://127.0.0.1:52011"
	isOurs := func(_ int, target string) bool { return target == ours }
	tailnetOnly := ServePort{Mounts: map[string]string{"/": "http://127.0.0.1:8501"}}
	public := func(mounts map[string]string) ServePort { return ServePort{Funnel: true, Mounts: mounts} }
	other := map[string]string{"/": "http://127.0.0.1:3000"}
	for _, c := range []struct {
		name string
		s    Serve
		want int // 0: no port
	}{
		{"this Mac: 443 tailnet-only, 8443 and 10000 public", Serve{443: tailnetOnly, 8443: public(other), 10000: public(other)}, 8443},
		{"a free port beats sharing a public one", Serve{8443: public(other), 10000: public(other)}, 443},
		{"our leftover mount wins", Serve{443: tailnetOnly, 8443: public(other), 10000: public(map[string]string{"/": "x", "/tailbox": ours})}, 10000},
		{"our leftover alone on a port whose Funnel was turned off", Serve{443: {Mounts: map[string]string{"/tailbox": ours}}, 8443: public(other)}, 443},
		{"another service's /tailbox is skipped", Serve{443: tailnetOnly, 8443: public(map[string]string{"/tailbox": "http://127.0.0.1:9"}), 10000: public(other)}, 10000},
		{"never publish a tailnet-only service, even next to our leftover", Serve{443: {Mounts: map[string]string{"/": "http://127.0.0.1:8501", "/tailbox": ours}}, 8443: tailnetOnly, 10000: tailnetOnly}, 0},
		{"a raw TCP forward is never shared", Serve{443: {TCP: true}, 8443: {TCP: true, Funnel: true}, 10000: tailnetOnly}, 0},
	} {
		got, err := PickFunnel(c.s, []int{10000, 443, 8443}, "/tailbox", isOurs)
		if got != c.want || (err == nil) != (c.want != 0) {
			t.Errorf("%s: got %d %v, want %d", c.name, got, err, c.want)
		}
	}
}

func TestParsePing(t *testing.T) {
	direct, err := parsePing("pong from lab-server (100.64.0.10) via DERP(tok) in 31ms\npong from lab-server (100.64.0.10) via 203.0.113.5:41641 in 2ms\n", nil)
	if err != nil || !direct.Direct || direct.Ms != 2 {
		t.Fatalf("direct: %+v %v", direct, err)
	}
	relay, err := parsePing("pong from x (100.1.1.1) via DERP(tok) in 40ms\n", nil)
	if err != nil || relay.Direct || relay.Via != "DERP(tok)" {
		t.Fatalf("relay: %+v %v", relay, err)
	}
	if _, err := parsePing(`ping "100.64.0.20" timed out`, nil); err == nil {
		t.Fatal("no pong must be an error")
	}
	if !IsTailnetIP("100.64.0.10") || IsTailnetIP("192.168.0.4") || !IsTailnetIP("fd7a:115c:a1e0::10") {
		t.Fatal("IsTailnetIP")
	}
}
