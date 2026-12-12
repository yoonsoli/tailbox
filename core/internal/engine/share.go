package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"tailbox/internal/platform"
	"tailbox/internal/server"
	"tailbox/internal/tailscale"
)

// Share is one folder served through doors: always the tailnet door, and the
// public door when a password is set. Each door has its own server and
// loopback listener, so the public listener never trusts identity headers.
type Share struct {
	Folder    string
	Allow     []string
	URL       string // tailnet door
	PublicURL string // public door; "" when it is off or failed
	PublicErr string // why the public door failed; the tailnet door still runs
	doors     []*door
}

type door struct {
	ep  tailscale.Endpoint
	url string
	srv *server.Server
	hs  *http.Server
}

type StartOptions struct {
	Folder   string
	Port     int
	Allow    []string            // default: this machine owner's login
	Password server.PasswordHash // also open the public door with this password; "" = tailnet only
	Version  string
	Init     bool   // create .tailbox/id (an explicit "share this folder")
	Record   string // file remembering which serve targets are ours ("" = DefaultConfigDir)
}

const publicMount = "/tailbox"

// StartShare serves opt.Folder at https://<this node>:<port>/ for the tailnet
// and, with a password, read-only at https://<this node>[:port]/tailbox/ for
// anyone through Funnel. It adds and removes only its own mounts and never
// changes another handler or a port's Funnel flag that it did not set.
func StartShare(ctx context.Context, opt StartOptions) (*Share, error) {
	if opt.Port == 0 {
		opt.Port = 10443
	}
	if opt.Record == "" {
		opt.Record = filepath.Join(DefaultConfigDir(), "share-serve.json")
	}
	st, err := tailscale.GetStatus(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Running {
		return nil, fmt.Errorf("Tailscale이 꺼져 있어요 (%s)", st.BackendState)
	}
	allow := opt.Allow
	if len(allow) == 0 {
		allow = []string{st.Self.User}
	}
	folder, err := filepath.Abs(expandHome(opt.Folder))
	if err != nil {
		return nil, err
	}
	served, err := tailscale.ServeStatus(ctx)
	if err != nil {
		return nil, err
	}
	tailnet := tailscale.Endpoint{Port: opt.Port, Mount: "/"}
	if err := tailnetFree(served, tailnet, opt.Record); err != nil {
		return nil, err
	}

	srv, err := server.New(server.Config{Root: folder, Identity: true, Allow: allow, Version: opt.Version, Name: st.Self.Name, Settle: 2 * time.Second})
	if err != nil {
		return nil, err
	}
	if opt.Init {
		if err := srv.Init(); err != nil {
			srv.Close()
			return nil, err
		}
	}
	d, served, err := openDoor(ctx, opt.Record, tailnet, srv, st.Self.DNSName)
	if err != nil {
		return nil, err
	}
	sh := &Share{Folder: folder, Allow: allow, URL: d.url, doors: []*door{d}}
	if opt.Password != "" {
		if err := sh.openPublic(ctx, opt, st.Self, served); err != nil {
			sh.PublicErr = err.Error()
		}
	}
	return sh, nil
}

// tailnetFree refuses a port holding anything but our own mounts, and a port
// with Funnel on even then: `tailscale serve` there would switch Funnel off.
func tailnetFree(served tailscale.Serve, ep tailscale.Endpoint, record string) error {
	sp := served[ep.Port]
	if sp.Funnel {
		return fmt.Errorf("포트 %d는 인터넷에 공개(Funnel)되어 있어서 쓸 수 없어요. 다른 포트를 고르세요", ep.Port)
	}
	if sp.TCP {
		return fmt.Errorf("포트 %d는 이미 다른 서비스(tcp)가 쓰고 있어요. 다른 포트를 고르세요", ep.Port)
	}
	for mount, target := range sp.Mounts {
		if !ours(record, tailscale.Endpoint{Port: ep.Port, Mount: mount}, target) {
			return fmt.Errorf("포트 %d는 이미 다른 서비스(%s)가 쓰고 있어요. 다른 포트를 고르세요", ep.Port, target)
		}
	}
	return nil
}

func (sh *Share) openPublic(ctx context.Context, opt StartOptions, self tailscale.Self, served tailscale.Serve) error {
	if !self.Funnel {
		return errors.New(platform.ThisComputer + "에서는 Funnel을 쓸 수 없어요. Tailscale 관리 화면의 Access controls에서 이 기기에 funnel 속성을 허용해 주세요")
	}
	port, err := tailscale.PickFunnel(served, self.FunnelPorts, publicMount, func(port int, target string) bool {
		return ours(opt.Record, tailscale.Endpoint{Port: port, Mount: publicMount, Funnel: true}, target)
	})
	if err != nil {
		return err
	}
	srv, err := server.New(server.Config{
		Root: sh.Folder, Password: opt.Password, ReadOnly: true, Prefix: publicMount,
		Version: opt.Version, Name: self.Name, Settle: 2 * time.Second,
	})
	if err != nil {
		return err
	}
	d, _, err := openDoor(ctx, opt.Record, tailscale.Endpoint{Port: port, Mount: publicMount, Funnel: true}, srv, self.DNSName)
	if err != nil {
		return err
	}
	sh.doors = append(sh.doors, d)
	sh.PublicURL = d.url
	return nil
}

// openDoor serves srv on 127.0.0.1:<random> and points ep at it. It takes
// ownership of srv and returns the serve config as tailscale reports it after
// the change.
func openDoor(ctx context.Context, record string, ep tailscale.Endpoint, srv *server.Server, host string) (*door, tailscale.Serve, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		srv.Close()
		return nil, nil, err
	}
	d := &door{ep: ep, srv: srv, hs: &http.Server{Handler: srv, ReadHeaderTimeout: 30 * time.Second}}
	go d.hs.Serve(ln)
	target := "http://" + ln.Addr().String()
	remember(record, ep, target)
	sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := tailscale.Expose(sctx, ep, target); err != nil {
		d.close()
		return nil, nil, err
	}
	now, err := tailscale.ServeStatus(sctx)
	if err != nil || now[ep.Port].Mounts[ep.Mount] != target || now[ep.Port].Funnel != ep.Funnel {
		d.stop(ctx)
		if err == nil {
			err = fmt.Errorf("tailscale이 포트 %d의 %s를 설정하지 않았어요", ep.Port, ep.Mount)
		}
		return nil, nil, err
	}
	if ep.Port != 443 {
		host += ":" + strconv.Itoa(ep.Port)
	}
	d.url = "https://" + host + strings.TrimSuffix(ep.Mount, "/") + "/"
	return d, now, nil
}

// Stop removes this share's mounts and stops its servers.
func (s *Share) Stop(ctx context.Context) error {
	var errs []error
	for _, d := range slices.Backward(s.doors) {
		errs = append(errs, d.stop(ctx))
	}
	return errors.Join(errs...)
}

func (d *door) stop(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err := tailscale.Unexpose(ctx, d.ep)
	d.close()
	return err
}

func (d *door) close() {
	d.hs.Close()
	d.srv.Close()
}

func recordKey(ep tailscale.Endpoint) string { return strconv.Itoa(ep.Port) + ep.Mount }

// ours reports whether target at ep is TailBox's own: recorded by an earlier
// run (its server may have died with the app), or a live TailBox server.
func ours(record string, ep tailscale.Endpoint, target string) bool {
	var m map[string]string
	if b, err := os.ReadFile(record); err == nil && json.Unmarshal(b, &m) == nil {
		// Records before mounts were keyed by port alone and always meant "/".
		if m[recordKey(ep)] == target || (ep.Mount == "/" && m[strconv.Itoa(ep.Port)] == target) {
			return true
		}
	}
	if !strings.HasPrefix(target, "http://127.0.0.1:") {
		return false
	}
	c := http.Client{Timeout: time.Second}
	resp, err := c.Get(target + "/api/whoami")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.Header.Get("X-TailBox") != ""
}

func remember(record string, ep tailscale.Endpoint, target string) {
	m := map[string]string{}
	if b, err := os.ReadFile(record); err == nil {
		json.Unmarshal(b, &m)
	}
	m[recordKey(ep)] = target
	b, _ := json.Marshal(m)
	writeFileAtomic(record, b)
}

// shareReply is GET /api/share. Its Public shadows ShareConfig.Public, so the
// stored password hash never leaves the engine.
type shareReply struct {
	ShareConfig
	Public struct {
		Enabled     bool `json:"enabled"`
		HasPassword bool `json:"hasPassword"`
	} `json:"public"`
}

// shareRequest is POST /api/share. An empty Public.Password keeps the stored hash.
type shareRequest struct {
	ShareConfig
	Public struct {
		Enabled  bool   `json:"enabled"`
		Password string `json:"password"`
	} `json:"public"`
}

// NewPublicPassword hashes a password for the public link. The app and
// `tailbox share --public` both come through here, so they share one rule.
func NewPublicPassword(plain string) (server.PasswordHash, error) {
	if utf8.RuneCountInString(plain) < 8 {
		return "", errors.New("비밀번호는 8자 이상이어야 해요")
	}
	return server.NewPasswordHash(plain)
}

func (e *Engine) getShare(*http.Request) (any, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.shareReplyLocked(), nil
}

func (e *Engine) shareReplyLocked() shareReply {
	var r shareReply
	r.ShareConfig = e.cfg.Share
	if r.AllowUsers == nil {
		r.AllowUsers = []string{}
	}
	if r.Port == 0 {
		r.Port = 10443
	}
	r.Enabled = e.share != nil
	r.Public.Enabled = e.cfg.Share.Public.Enabled
	r.Public.HasPassword = e.cfg.Share.Public.PasswordHash != ""
	return r
}

func (e *Engine) setShare(r *http.Request) (any, error) {
	var req shareRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	c := req.ShareConfig
	if c.Port == 0 {
		c.Port = 10443
	}
	if c.Enabled {
		if c.Folder == "" {
			return nil, badRequest("공유할 폴더를 골라 주세요")
		}
		if st, err := os.Stat(expandHome(c.Folder)); err != nil || !st.IsDir() {
			return nil, badRequest("폴더가 없어요: %s", c.Folder)
		}
	}
	e.mu.Lock()
	c.Public = e.cfg.Share.Public
	e.mu.Unlock()
	c.Public.Enabled = c.Enabled && req.Public.Enabled
	if pw := req.Public.Password; pw != "" {
		h, err := NewPublicPassword(pw)
		if err != nil {
			return nil, badRequest("%v", err)
		}
		c.Public.PasswordHash = h
	}
	if c.Public.Enabled && c.Public.PasswordHash == "" {
		return nil, badRequest("공개 링크에 쓸 비밀번호를 정해 주세요")
	}

	e.mu.Lock()
	old := e.share
	e.share = nil
	e.mu.Unlock()
	if old != nil {
		old.Stop(r.Context())
	}
	var err error
	if c.Enabled {
		err = e.enableShare(r.Context(), c, true)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		e.shareErr = err.Error()
		c.Enabled, c.Public.Enabled = false, false
	} else {
		e.shareErr = ""
	}
	e.cfg.Share = c
	if serr := e.saveLocked(); err == nil {
		err = serr
	}
	if err != nil {
		return nil, &httpError{409, "share_failed", err}
	}
	if e.share != nil {
		e.log.add("", "info", "공유를 켰어요: "+e.share.URL)
	} else {
		e.log.add("", "info", "공유를 껐어요")
	}
	return e.shareReplyLocked(), nil
}

func (e *Engine) enableShare(ctx context.Context, c ShareConfig, init bool) error {
	var pw server.PasswordHash
	if c.Public.Enabled {
		pw = c.Public.PasswordHash
	}
	sh, err := StartShare(ctx, StartOptions{
		Folder: c.Folder, Port: c.Port, Allow: c.AllowUsers, Password: pw, Version: e.opt.Version, Init: init,
		Record: filepath.Join(e.dir, "share-serve.json"),
	})
	if err != nil {
		return err
	}
	if sh.PublicURL != "" {
		e.log.add("", "info", "공개 링크를 열었어요: "+sh.PublicURL)
	}
	if sh.PublicErr != "" {
		e.log.add("", "warn", "공개 링크를 열지 못했어요: "+sh.PublicErr)
	}
	e.mu.Lock()
	e.share = sh
	e.mu.Unlock()
	return nil
}
