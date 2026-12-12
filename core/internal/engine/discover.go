package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"tailbox/internal/platform"
	"tailbox/internal/remote"
	"tailbox/internal/tailscale"
	"tailbox/internal/tree"
)

// SSHHost is one Host alias from ~/.ssh/config (the UI's SSHHost).
type SSHHost struct {
	Alias        string   `json:"alias"`
	HostName     string   `json:"hostName"`
	Port         int      `json:"port"`
	User         string   `json:"user"`
	IdentityFile string   `json:"identityFile,omitempty"`
	Peer         *peerRef `json:"peer"`
}

type peerRef struct {
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

// ParseSSHConfig reads Host blocks with concrete aliases (no *, ?, or !
// patterns). Within a block the first value of each keyword wins, as in ssh.
// Include and Match are not followed; `ssh -G` resolves those at connect time.
func ParseSSHConfig(r io.Reader) []SSHHost {
	var hosts []SSHHost
	var block []int
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// keyword, then whitespace and/or one '=', then the value
		end := strings.IndexAny(line, " \t=")
		if end < 0 {
			continue
		}
		key := strings.ToLower(line[:end])
		val := strings.TrimSpace(line[end:])
		val = strings.Trim(strings.TrimSpace(strings.TrimPrefix(val, "=")), `"`)
		switch key {
		case "host":
			block = nil
			for _, alias := range strings.Fields(val) {
				if !strings.ContainsAny(alias, "*?!") {
					hosts = append(hosts, SSHHost{Alias: alias})
					block = append(block, len(hosts)-1)
				}
			}
		case "match":
			block = nil
		case "hostname", "port", "user", "identityfile":
			for _, i := range block {
				h := &hosts[i]
				switch {
				case key == "hostname" && h.HostName == "":
					h.HostName = val
				case key == "port" && h.Port == 0:
					h.Port, _ = strconv.Atoi(val)
				case key == "user" && h.User == "":
					h.User = val
				case key == "identityfile" && h.IdentityFile == "":
					h.IdentityFile = val
				}
			}
		}
	}
	for i := range hosts {
		h := &hosts[i]
		if h.HostName == "" {
			h.HostName = h.Alias
		}
		if h.Port == 0 {
			h.Port = 22
		}
		if h.User == "" {
			if u, err := user.Current(); err == nil {
				h.User = u.Username
			}
		}
	}
	return hosts
}

func matchPeer(hostName string, peers []tailscale.Peer) *tailscale.Peer {
	h := strings.TrimSuffix(strings.ToLower(hostName), ".")
	for i, p := range peers {
		dns := strings.ToLower(p.DNSName)
		if h == p.IP || h == dns || h == strings.ToLower(p.Name) {
			return &peers[i]
		}
	}
	return nil
}

type peerJSON struct {
	Name    string `json:"name"`
	DNSName string `json:"dnsName"`
	IP      string `json:"ip"`
	OS      string `json:"os"`
	Online  bool   `json:"online"`
	TailBox bool   `json:"tailbox"`
}

func (e *Engine) discover(r *http.Request) (any, error) {
	st, err := e.ts.get(r.Context(), 0)
	var peers []tailscale.Peer
	if st != nil {
		peers = st.Peers
	}
	hosts := []SSHHost{}
	if f, err := os.Open(filepath.Join(homeDir(), ".ssh", "config")); err == nil {
		hosts = ParseSSHConfig(f)
		f.Close()
	}
	for i := range hosts {
		if p := matchPeer(hosts[i].HostName, peers); p != nil {
			hosts[i].Peer = &peerRef{Name: p.Name, Online: p.Online}
		}
	}
	out := make([]peerJSON, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		out[i] = peerJSON{Name: p.Name, DNSName: p.DNSName, IP: p.IP, OS: p.OS, Online: p.Online}
		if p.Online {
			wg.Add(1)
			go func() { defer wg.Done(); out[i].TailBox = probeTailBox(r.Context(), p.DNSName) }()
		}
	}
	wg.Wait()
	return map[string]any{"tailscale": infoOf(st, err), "sshHosts": hosts, "peers": out}, nil
}

func probeTailBox(ctx context.Context, dnsName string) bool {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+dnsName+":10443/api/v1/ping", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.Header.Get("X-TailBox") != ""
}

type step struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	MS     int64  `json:"ms"`
	Detail string `json:"detail"`
	hint   string
}

type testResult struct {
	OK            bool   `json:"ok"`
	Steps         []step `json:"steps"`
	Home          string `json:"home"`
	SuggestedPath string `json:"suggestedPath"`
	Hint          string `json:"hint"`
}

var stepLabels = map[string]string{
	"tailscale": "Tailscale 연결", "reach": "서버에 닿는지", "ssh": "SSH 로그인", "helper": "도우미 준비", "ping": "TailBox 응답",
}

func runSteps(res *testResult, ids []string, fns []func() (detail, hint string, err error)) {
	for i, fn := range fns {
		start := time.Now()
		detail, hint, err := fn()
		s := step{ID: ids[i], Label: stepLabels[ids[i]], OK: err == nil, MS: time.Since(start).Milliseconds(), Detail: detail}
		if err != nil {
			var se *remote.SSHError
			if errors.As(err, &se) {
				s.Detail, hint = se.Detail, se.Hint
			} else if s.Detail == "" {
				s.Detail = err.Error()
			}
			res.Hint = hint
		}
		res.Steps = append(res.Steps, s)
		if err != nil {
			return
		}
	}
	res.OK = true
}

func (e *Engine) test(r *http.Request) (any, error) {
	var body struct {
		Remote remote.Spec `json:"remote"`
	}
	if err := decode(r, &body); err != nil {
		return nil, err
	}
	sp := body.Remote
	if err := validSpec(sp, false); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	res := &testResult{Steps: []step{}}
	if sp.Kind == "tailscale" {
		e.testShare(ctx, sp, res)
	} else {
		e.testSSH(ctx, sp, res)
	}
	return res, nil
}

func (e *Engine) tailscaleStep(ctx context.Context, host string) (string, string, error) {
	st, err := e.ts.get(ctx, 0)
	onTailnet := tailscale.IsTailnetIP(host) || strings.HasSuffix(strings.TrimSuffix(host, "."), ".ts.net")
	switch {
	case err != nil && onTailnet:
		return "", platform.ThisComputer + "에 Tailscale을 설치하고 로그인하세요.", err
	case err == nil && !st.Running && onTailnet:
		return "꺼져 있어요 (" + st.BackendState + ")", platform.Tray + "의 Tailscale 아이콘에서 연결을 켜세요.", errors.New("tailscale stopped")
	case !onTailnet:
		return "Tailscale을 거치지 않는 주소예요", "", nil
	}
	return "연결됨 (" + st.Self.Name + ")", "", nil
}

func reachStep(ctx context.Context, host string, port int) (string, string, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		hint := "서버에 닿지 않아요. 서버가 켜져 있는지, 서버의 Tailscale이 연결되어 있는지 확인하세요."
		var dnsErr *net.DNSError
		switch {
		case errors.As(err, &dnsErr):
			hint = "서버 주소를 찾지 못했어요. 주소 철자를 확인하고, Tailscale 이름이라면 Tailscale이 켜져 있는지 확인하세요."
		case strings.Contains(err.Error(), "refused"):
			hint = "서버에는 닿았지만 그 포트가 닫혀 있어요. 포트 번호를 확인하세요."
		}
		return err.Error(), hint, err
	}
	conn.Close()
	return addr + " 열림", "", nil
}

func (e *Engine) testSSH(ctx context.Context, sp remote.Spec, res *testResult) {
	host, port, rerr := remote.ResolveSSH(ctx, sp)
	if rerr != nil {
		host, port = sp.Host, max(sp.Port, 22)
	}
	var probe *remote.Probe
	var helperFile, helperName string
	runSteps(res, []string{"tailscale", "reach", "ssh", "helper", "ping"}, []func() (string, string, error){
		func() (string, string, error) { return e.tailscaleStep(ctx, host) },
		func() (string, string, error) { return reachStep(ctx, host, port) },
		func() (string, string, error) {
			var err error
			if probe, err = remote.ProbeSSH(ctx, sp); err != nil {
				return "", "", err
			}
			res.Home = probe.Home
			res.SuggestedPath = strings.TrimSuffix(probe.Home, "/") + "/TailBox"
			return probe.Uname + ", " + probe.Home, "", nil
		},
		func() (string, string, error) {
			var err error
			if helperFile, helperName, err = remote.HelperFor(probe, e.opt.HelperDir); err != nil {
				return "", "", err
			}
			if probe.HasHelper(helperName) {
				return "이미 올라가 있어요", "", nil
			}
			st, _ := os.Stat(helperFile)
			start := time.Now()
			if err := remote.InstallHelper(ctx, sp, probe, helperFile, helperName); err != nil {
				return "", "", err
			}
			return fmt.Sprintf("올렸어요 (%.1f MB, %.1f초)", float64(st.Size())/1e6, time.Since(start).Seconds()), "", nil
		},
		func() (string, string, error) {
			browse := sp
			browse.ReadOnly = true
			rem, err := remote.StartTunnel(ctx, browse, probe, helperName)
			if err != nil {
				return "", "", err
			}
			defer rem.Close()
			info, err := rem.Ping(ctx)
			if err != nil {
				return "", "도우미가 시작됐지만 응답이 이상해요. 다시 시도하세요.", err
			}
			return "TailBox " + info.Version + " (" + info.OS + "/" + info.Arch + ")", "", nil
		},
	})
}

func (e *Engine) testShare(ctx context.Context, sp remote.Spec, res *testResult) {
	u, err := url.Parse(sp.URL)
	if err != nil || u.Hostname() == "" {
		res.Hint = "공유 주소가 이상해요"
		return
	}
	port, _ := strconv.Atoi(u.Port())
	if port == 0 {
		port = 443
	}
	runSteps(res, []string{"tailscale", "reach", "ping"}, []func() (string, string, error){
		func() (string, string, error) { return e.tailscaleStep(ctx, u.Hostname()) },
		func() (string, string, error) { return reachStep(ctx, u.Hostname(), port) },
		func() (string, string, error) {
			rem, err := remote.Tailscale(sp.URL)
			if err != nil {
				return "", "", err
			}
			defer rem.Close()
			info, err := rem.Ping(ctx)
			switch {
			case errors.Is(err, remote.ErrUnauthorized):
				who := "이 계정"
				if st, _ := e.ts.get(ctx, time.Minute); st != nil {
					who = st.Self.User
				}
				return "", "공유한 컴퓨터의 TailBox에서 " + who + "을(를) 허용 목록에 추가하세요.", err
			case errors.Is(err, remote.ErrNotInitialized):
				return "공유 폴더가 아직 준비되지 않았어요", "공유한 컴퓨터에서 공유를 껐다 다시 켜세요.", err
			case err != nil:
				return "", "그 주소에서 TailBox가 응답하지 않아요. 상대 컴퓨터에서 'TailBox 공유'가 켜져 있는지 확인하세요.", err
			}
			res.Home, res.SuggestedPath = "/", "/"
			return "TailBox " + info.Version + " · " + info.Name, "", nil
		},
	})
}

type browser struct {
	mu    sync.Mutex
	key   string
	r     remote.Remote
	timer *time.Timer
}

func (b *browser) get(ctx context.Context, sp remote.Spec, helperDir string) (remote.Remote, error) {
	sp.Path, sp.ReadOnly = "/", true
	key := sp.String() + "|" + sp.IdentityFile
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.r != nil && b.key == key {
		b.timer.Reset(2 * time.Minute)
		return b.r, nil
	}
	b.closeLocked()
	r, err := remote.Connect(ctx, sp, helperDir)
	if err != nil {
		return nil, err
	}
	b.key, b.r = key, r
	b.timer = time.AfterFunc(2*time.Minute, b.close)
	return r, nil
}

func (b *browser) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closeLocked()
}

func (b *browser) closeLocked() {
	if b.r != nil {
		b.r.Close()
		b.timer.Stop()
		b.r = nil
	}
}

func (e *Engine) remoteList(r *http.Request) (any, error) {
	var body struct {
		Remote remote.Spec `json:"remote"`
		Path   string      `json:"path"`
	}
	if err := decode(r, &body); err != nil {
		return nil, err
	}
	if err := validSpec(body.Remote, false); err != nil {
		return nil, err
	}
	rel, err := tree.Clean(body.Path)
	if err != nil {
		return nil, badRequest("폴더 경로가 이상해요: %s", body.Path)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	rem, err := e.browse.get(ctx, body.Remote, e.opt.HelperDir)
	if err != nil {
		return nil, err
	}
	ents, err := rem.List(ctx, rel)
	if errors.Is(err, remote.ErrDisconnected) {
		e.browse.close()
	}
	if err != nil {
		return nil, err
	}
	if ents == nil {
		ents = []remote.ListEntry{}
	}
	return map[string]any{"path": body.Path, "entries": ents}, nil
}

func (e *Engine) remoteSize(r *http.Request) (any, error) {
	var body struct {
		Remote remote.Spec `json:"remote"`
		Path   string      `json:"path"`
	}
	if err := decode(r, &body); err != nil {
		return nil, err
	}
	sp := body.Remote
	if err := validSpec(sp, false); err != nil {
		return nil, err
	}
	sp.Path, sp.ReadOnly = body.Path, true
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	rem, err := remote.Connect(ctx, sp, e.opt.HelperDir)
	var se *remote.SSHError
	if errors.As(err, &se) && se.Kind == "root" && strings.Contains(strings.ToLower(se.Detail), "no such file") {
		return map[string]int64{"files": 0, "bytes": 0}, nil // a folder that will be created
	}
	if err != nil {
		return nil, err
	}
	defer rem.Close()
	t, err := rem.Tree(ctx, "")
	if errors.Is(err, remote.ErrNotFound) {
		return map[string]int64{"files": 0, "bytes": 0}, nil
	}
	if err != nil {
		return nil, err
	}
	var files, bytes int64
	for _, en := range t.Entries {
		if en.Kind == tree.File {
			files++
			bytes += en.Size
		}
	}
	return map[string]int64{"files": files, "bytes": bytes}, nil
}
