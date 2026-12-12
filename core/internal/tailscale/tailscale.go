// Package tailscale wraps the parts of the tailscale CLI TailBox uses: status,
// ping, and serve or funnel for TailBox's own mounts. It adds and removes only
// those mounts and never changes another handler or a port's Funnel flag.
package tailscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"tailbox/internal/platform"
)

var ErrNotInstalled = errors.New("Tailscale이 설치되어 있지 않아요")

// CLI finds the tailscale command: on PATH, else where the Tailscale app installs it.
func CLI() (string, error) {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p, nil
	}
	if _, err := os.Stat(installedCLI()); err == nil {
		return installedCLI(), nil
	}
	return "", ErrNotInstalled
}

func run(ctx context.Context, args ...string) ([]byte, error) {
	cli, err := CLI()
	if err != nil {
		return nil, err
	}
	var out, errb bytes.Buffer
	cmd := platform.Hide(exec.CommandContext(ctx, cli, args...))
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		return out.Bytes(), fmt.Errorf("tailscale %s: %v: %s", strings.Join(args, " "), err, msg)
	}
	return out.Bytes(), nil
}

type Self struct {
	Name        string   `json:"name"`
	DNSName     string   `json:"dnsName"`
	IP          string   `json:"ip"`
	IPs         []string `json:"ips"`
	User        string   `json:"user"`
	Funnel      bool     `json:"funnel"`      // the tailnet policy lets this node use Funnel
	FunnelPorts []int    `json:"funnelPorts"` // the only ports Funnel accepts
}

type Peer struct {
	Name    string `json:"name"`
	DNSName string `json:"dnsName"`
	IP      string `json:"ip"`
	OS      string `json:"os"`
	Online  bool   `json:"online"`
	User    string `json:"user"` // owner's login; shared-in nodes belong to another tailnet's user
}

type Status struct {
	Running      bool   `json:"running"`
	BackendState string `json:"backendState"`
	Self         Self   `json:"self"`
	Peers        []Peer `json:"peers"`
}

func GetStatus(ctx context.Context) (*Status, error) {
	out, err := run(ctx, "status", "--json")
	if err != nil && len(out) == 0 {
		return nil, err
	}
	return ParseStatus(out)
}

type rawNode struct {
	HostName      string
	DNSName       string
	TailscaleIPs  []string
	OS            string
	Online        bool
	UserID        int64
	LastHandshake time.Time
	CapMap        map[string]json.RawMessage
}

const funnelPortsCap = "https://tailscale.com/cap/funnel-ports?ports="

func funnelPorts(caps map[string]json.RawMessage) []int {
	for k := range caps {
		list, ok := strings.CutPrefix(k, funnelPortsCap)
		if !ok {
			continue
		}
		var ports []int
		for _, p := range strings.Split(list, ",") {
			if n, err := strconv.Atoi(p); err == nil {
				ports = append(ports, n)
			}
		}
		sort.Ints(ports)
		return ports
	}
	return []int{443, 8443, 10000}
}

// ParseStatus reads `tailscale status --json`.
func ParseStatus(b []byte) (*Status, error) { return parseStatus(b, time.Now()) }

func parseStatus(b []byte, now time.Time) (*Status, error) {
	var raw struct {
		BackendState string
		Self         rawNode
		Peer         map[string]rawNode
		User         map[string]struct{ LoginName string }
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("tailscale status: %w", err)
	}
	login := func(id int64) string { return raw.User[strconv.FormatInt(id, 10)].LoginName }
	_, funnel := raw.Self.CapMap["funnel"]
	st := &Status{
		Running:      raw.BackendState == "Running",
		BackendState: raw.BackendState,
		Self: Self{
			Name: nodeName(raw.Self), DNSName: strings.TrimSuffix(raw.Self.DNSName, "."),
			IP: firstV4(raw.Self.TailscaleIPs), IPs: raw.Self.TailscaleIPs, User: login(raw.Self.UserID),
			Funnel: funnel, FunnelPorts: funnelPorts(raw.Self.CapMap),
		},
		Peers: []Peer{},
	}
	for _, p := range raw.Peer {
		if p.DNSName == "" {
			continue // funnel ingress and other nodes with no name are not devices
		}
		st.Peers = append(st.Peers, Peer{
			Name: nodeName(p), DNSName: strings.TrimSuffix(p.DNSName, "."), IP: firstV4(p.TailscaleIPs),
			// Control's Online flag goes stale for nodes shared in from another
			// tailnet; a WireGuard handshake in the last 3 minutes (they repeat
			// every 2 while traffic flows) proves the peer is up.
			OS: p.OS, Online: p.Online || now.Sub(p.LastHandshake) < 3*time.Minute, User: login(p.UserID),
		})
	}
	sort.Slice(st.Peers, func(i, j int) bool { return st.Peers[i].Name < st.Peers[j].Name })
	return st, nil
}

func nodeName(n rawNode) string {
	if label, _, _ := strings.Cut(n.DNSName, "."); label != "" {
		return label
	}
	return n.HostName
}

func firstV4(ips []string) string {
	for _, ip := range ips {
		if p := net.ParseIP(ip); p != nil && p.To4() != nil {
			return ip
		}
	}
	if len(ips) > 0 {
		return ips[0]
	}
	return ""
}

// IsTailnetIP reports whether ip is in Tailscale's CGNAT range or its IPv6 ULA.
func IsTailnetIP(ip string) bool {
	p := net.ParseIP(ip)
	if p == nil {
		return false
	}
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	_, ula, _ := net.ParseCIDR("fd7a:115c:a1e0::/48")
	return cgnat.Contains(p) || ula.Contains(p)
}

type PingResult struct {
	Direct bool    `json:"direct"`
	Via    string  `json:"via"` // "203.0.113.5:41641" or "DERP(tok)"
	Ms     float64 `json:"ms"`
}

var pongRe = regexp.MustCompile(`pong from \S+ \(([^)]*)\) via (\S+) in ([0-9.]+)ms`)

// Ping runs `tailscale ping`, which stops at the first direct pong.
func Ping(ctx context.Context, ip string) (*PingResult, error) {
	out, err := run(ctx, "ping", "-c", "5", "--timeout", "3s", ip)
	return parsePing(string(out), err)
}

func parsePing(out string, runErr error) (*PingResult, error) {
	m := pongRe.FindAllStringSubmatch(out, -1)
	if len(m) == 0 {
		if runErr == nil {
			runErr = errors.New("no pong")
		}
		return nil, runErr
	}
	last := m[len(m)-1]
	ms, _ := strconv.ParseFloat(last[3], 64)
	return &PingResult{Direct: !strings.HasPrefix(last[2], "DERP("), Via: last[2], Ms: ms}, nil
}

// ServePort is one port in this node's serve config.
type ServePort struct {
	Funnel bool
	TCP    bool              // raw TCP forward, no web handlers
	Mounts map[string]string // mount path -> target ("http://127.0.0.1:N", "path:...", "web")
}

// Serve is this node's serve config by port.
type Serve map[int]ServePort

// ServeStatus reads this node's serve and funnel config.
func ServeStatus(ctx context.Context) (Serve, error) {
	out, err := run(ctx, "serve", "status", "--json")
	if err != nil {
		return nil, err
	}
	return parseServe(out)
}

func parseServe(b []byte) (Serve, error) {
	var raw struct {
		TCP map[string]struct{ TCPForward string }
		Web map[string]struct {
			Handlers map[string]struct{ Proxy, Path string }
		}
		AllowFunnel map[string]bool
	}
	if len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, &raw); err != nil {
			return nil, fmt.Errorf("tailscale serve status: %w", err)
		}
	}
	out := Serve{}
	port := func(hostport string) (int, bool) {
		_, p, err := net.SplitHostPort(hostport)
		n, err2 := strconv.Atoi(p)
		return n, err == nil && err2 == nil
	}
	for p, h := range raw.TCP {
		if n, err := strconv.Atoi(p); err == nil && h.TCPForward != "" {
			out[n] = ServePort{TCP: true}
		}
	}
	for hostport, w := range raw.Web {
		n, ok := port(hostport)
		if !ok {
			continue
		}
		sp := out[n]
		if sp.Mounts == nil {
			sp.Mounts = map[string]string{}
		}
		for mount, h := range w.Handlers {
			switch {
			case h.Proxy != "":
				sp.Mounts[mount] = h.Proxy
			case h.Path != "":
				sp.Mounts[mount] = "path:" + h.Path
			default:
				sp.Mounts[mount] = "web"
			}
		}
		out[n] = sp
	}
	for hostport, on := range raw.AllowFunnel {
		if n, ok := port(hostport); ok && on {
			sp := out[n]
			sp.Funnel = true
			out[n] = sp
		}
	}
	return out, nil
}

// Endpoint is one HTTPS entry point on this node.
type Endpoint struct {
	Port   int
	Mount  string // "/" or "/tailbox"
	Funnel bool   // public internet when true, tailnet only otherwise
}

// verb picks the CLI command. `tailscale serve` on a port clears that port's
// Funnel flag, so a funnel endpoint must always go through `tailscale funnel`.
func (ep Endpoint) verb() string {
	if ep.Funnel {
		return "funnel"
	}
	return "serve"
}

// Expose points ep at target (http://127.0.0.1:N) in the background. It
// replaces only the handler at ep.Mount; the port's other mounts stay.
func Expose(ctx context.Context, ep Endpoint, target string) error {
	_, err := run(ctx, ep.verb(), "--bg", "--https="+strconv.Itoa(ep.Port), "--set-path="+ep.Mount, target)
	return err
}

// Unexpose removes only ep's mount. Without --set-path, `off` would remove
// every mount on the port.
func Unexpose(ctx context.Context, ep Endpoint) error {
	_, err := run(ctx, ep.verb(), "--https="+strconv.Itoa(ep.Port), "--set-path="+ep.Mount, "off")
	return err
}

// PickFunnel chooses where the public mount goes. Order: a port whose mount is
// already ours (left over from a crash), then a port nothing uses, then the
// lowest port that already has Funnel on and no handler at mount.
// It never picks a tailnet-only port another service uses, because turning
// Funnel on there would publish that service.
func PickFunnel(s Serve, ports []int, mount string, ours func(port int, target string) bool) (int, error) {
	rank := func(p int) int {
		sp := s[p]
		target, taken := sp.Mounts[mount]
		others := len(sp.Mounts)
		if taken {
			others--
		}
		switch {
		case sp.TCP || (!sp.Funnel && others > 0):
			return -1
		case taken && ours(p, target):
			return 0
		case taken:
			return -1
		case others == 0:
			return 1
		default:
			return 2
		}
	}
	sorted := append([]int(nil), ports...)
	sort.Ints(sorted)
	best, bestRank := 0, -1
	for _, p := range sorted {
		if r := rank(p); r >= 0 && (bestRank < 0 || r < bestRank) {
			best, bestRank = p, r
		}
	}
	if bestRank < 0 {
		return 0, fmt.Errorf("Funnel을 쓸 수 있는 포트(%s)를 모두 다른 서비스가 쓰고 있어서 공개 링크를 둘 곳이 없어요", joinInts(sorted))
	}
	return best, nil
}

func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ", ")
}
