package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"tailbox/internal/platform"
)

// Version names the helper binary on SSH hosts. main sets it from -ldflags.
var Version = "dev"

// SSHError is a failed SSH step with a plain-language hint for the wizard.
type SSHError struct {
	Kind   string // dns, refused, unreachable, auth, hostkey, forward, helper, unsupported, disk, root, timeout, failed
	Hint   string // plain Korean, one or two sentences
	Detail string // the last lines ssh or the helper printed
}

func (e *SSHError) Error() string {
	if e.Detail == "" {
		return e.Hint
	}
	return e.Hint + " (" + e.Detail + ")"
}

var (
	hintUnreachable = "서버에 닿지 않아요. 서버가 켜져 있는지, 서버와 " + platform.ThisComputer + "의 Tailscale이 켜져 있는지 확인하세요."
	hintHostKey     = "서버의 신원(호스트 키)이 예전과 달라요. 서버를 다시 설치했다면 터미널에서 ssh-keygen -R <서버 주소>를 실행한 뒤 다시 시도하세요. 그런 적이 없다면 연결하지 마세요."
	hintAuth        = "서버가 로그인을 거부했어요. " + platform.ThisComputer + "의 SSH 키가 서버에 등록되어 있지 않아요. '비밀번호로 키 등록'을 한 번 하면 다음부터는 묻지 않아요."
	hintHelper      = "서버에는 아무것도 설치할 필요가 없어요(파이썬도 필요 없음). TailBox가 작은 도우미 파일을 서버의 ~/.cache/tailbox에 복사해 실행하는데, 그 단계가 실패했어요."
)

var sshFailures = []struct{ match, kind, hint string }{
	{"REMOTE HOST IDENTIFICATION HAS CHANGED", "hostkey", hintHostKey},
	{"Host key verification failed", "hostkey", hintHostKey},
	{"Could not resolve hostname", "dns", "서버 주소를 찾지 못했어요. 주소 철자를 확인하고, Tailscale 이름이라면 " + platform.ThisComputer + "의 Tailscale이 켜져 있는지 확인하세요."},
	{"Connection refused", "refused", "서버에는 닿았지만 SSH 포트가 닫혀 있어요. 포트 번호를 확인하세요."},
	{"Connection timed out", "unreachable", hintUnreachable},
	{"Operation timed out", "unreachable", hintUnreachable},
	{"No route to host", "unreachable", hintUnreachable},
	{"Network is unreachable", "unreachable", hintUnreachable},
	{"Permission denied", "auth", hintAuth},
	{"Too many authentication failures", "auth", hintAuth},
	{"Could not request local forwarding", "forward", platform.ThisComputer + "에서 터널용 포트를 열지 못했어요. 잠시 후 다시 시도하세요."},
	{"exec format error", "helper", "서버 CPU에 맞지 않는 도우미가 올라갔어요. 서버의 ~/.cache/tailbox 폴더를 지우고 다시 연결하세요."},
	{"cannot execute binary file", "helper", "서버 CPU에 맞지 않는 도우미가 올라갔어요. 서버의 ~/.cache/tailbox 폴더를 지우고 다시 연결하세요."},
	{"No space left on device", "disk", "서버 디스크가 가득 차서 도우미를 올리지 못했어요. 서버 공간을 비운 뒤 다시 시도하세요."},
	{"Disk quota exceeded", "disk", "서버 디스크 할당량이 가득 찼어요. 서버 공간을 비운 뒤 다시 시도하세요."},
	{"tailbox serve:", "root", "서버에서 그 폴더를 열지 못했어요. 경로가 맞는지, 그 폴더에 권한이 있는지 확인하세요."},
}

// Classify turns ssh's stderr into an SSHError.
func Classify(stderr string, err error) *SSHError {
	detail := lastLines(stderr, 3)
	for _, f := range sshFailures {
		if strings.Contains(stderr, f.match) {
			if f.kind == "root" {
				detail = lastLines(stderr[strings.LastIndex(stderr, f.match):], 1)
			}
			return &SSHError{Kind: f.kind, Hint: f.hint, Detail: detail}
		}
	}
	if detail == "" && err != nil {
		detail = err.Error()
	}
	return &SSHError{Kind: "failed", Hint: "SSH 연결이 끊겼어요. 잠시 후 다시 연결할게요.", Detail: detail}
}

func lastLines(s string, n int) string {
	var keep []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		// ssh's own notices are not the failure.
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "Warning: Permanently added") && !strings.Contains(l, "open failed: connect failed") && !strings.HasPrefix(l, "serving ") {
			keep = append(keep, l)
		}
	}
	if len(keep) > n {
		keep = keep[len(keep)-n:]
	}
	return strings.Join(keep, " / ")
}

func (s Spec) sshArgs(extra ...string) []string {
	args := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "StrictHostKeyChecking=accept-new"}
	if s.Port != 0 {
		args = append(args, "-p", strconv.Itoa(s.Port))
	}
	if s.User != "" {
		args = append(args, "-l", s.User)
	}
	if s.IdentityFile != "" {
		args = append(args, "-i", expandHome(s.IdentityFile), "-o", "IdentitiesOnly=yes")
	}
	args = append(args, extra...)
	return append(args, "--", s.Host)
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func runSSH(ctx context.Context, s Spec, stdin io.Reader, command string, extra ...string) (string, error) {
	cmd := platform.Hide(exec.CommandContext(ctx, "ssh", append(s.sshArgs(extra...), command)...))
	var out, errb bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &out, &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", Classify(errb.String(), err)
	}
	return out.String(), nil
}

// Probe is what one ssh round trip learns about a host.
type Probe struct {
	OS, Arch string // GOOS and GOARCH spelling ("linux", "amd64")
	Uname    string
	Home     string
	UID      string
	cached   map[string]bool
}

// ProbeSSH logs in once (BatchMode) and reads the platform, home, uid, and cached helpers.
func ProbeSSH(ctx context.Context, s Spec) (*Probe, error) {
	out, err := runSSH(ctx, s, nil, `echo TAILBOX-PROBE; uname -sm; echo "$HOME"; id -u; ls -1 "$HOME/.cache/tailbox/bin" 2>/dev/null; true`)
	if err != nil {
		return nil, err
	}
	_, out, ok := strings.Cut(out, "TAILBOX-PROBE\n") // skip anything a login script printed
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if !ok || len(lines) < 3 {
		return nil, &SSHError{Kind: "failed", Hint: "서버의 응답을 이해하지 못했어요.", Detail: lastLines(out, 3)}
	}
	p := &Probe{Uname: lines[0], Home: lines[1], UID: lines[2], cached: map[string]bool{}}
	for _, l := range lines[3:] {
		p.cached[l] = true
	}
	sys, mach, _ := strings.Cut(lines[0], " ")
	p.OS = strings.ToLower(sys)
	p.Arch = map[string]string{"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[mach]
	if (p.OS != "linux" && p.OS != "darwin") || p.Arch == "" {
		return p, &SSHError{Kind: "unsupported", Hint: "이 서버의 운영체제나 CPU(" + lines[0] + ")는 아직 지원하지 않아요. Linux 또는 macOS의 x86-64, ARM64만 지원해요."}
	}
	return p, nil
}

// HelperFor finds the helper binary for the probed platform in helperDir
// (default: <exe dir>/remote, then <exe dir>), or this executable when the
// platforms match. It returns the path and the remote file name to cache it as.
func HelperFor(p *Probe, helperDir string) (file, name string, err error) {
	exe, _ := os.Executable()
	dirs := []string{helperDir}
	if helperDir == "" {
		dirs = []string{filepath.Join(filepath.Dir(exe), "remote"), filepath.Dir(exe)}
	}
	names := []string{"tailbox-" + p.OS + "-" + p.Arch}
	if p.OS == "darwin" {
		names = append(names, "tailbox-darwin-universal")
	}
	for _, d := range dirs {
		for _, n := range names {
			if st, err := os.Stat(filepath.Join(d, n)); err == nil && st.Mode().IsRegular() {
				file = filepath.Join(d, n)
				break
			}
		}
		if file != "" {
			break
		}
	}
	if file == "" && p.OS == runtime.GOOS && p.Arch == runtime.GOARCH {
		file = exe
	}
	if file == "" {
		return "", "", &SSHError{Kind: "helper", Hint: hintHelper, Detail: "도우미 파일 " + names[0] + "을 찾지 못했어요"}
	}
	f, err := os.Open(file)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	h := sha256.New()
	io.Copy(h, f)
	// The hash in the name keeps a rebuilt "dev" binary from reusing a stale helper.
	return file, "tailbox-" + Version + "-" + hex.EncodeToString(h.Sum(nil))[:10], nil
}

// HelperPath is where the helper lives on the host.
func (p *Probe) HelperPath(name string) string { return p.Home + "/.cache/tailbox/bin/" + name }

// HasHelper reports whether the probe saw name in the host's cache.
func (p *Probe) HasHelper(name string) bool { return p.cached[name] }

// InstallHelper streams the helper to the host and publishes it with an atomic mv.
func InstallHelper(ctx context.Context, s Spec, p *Probe, file, name string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	dir := p.Home + "/.cache/tailbox/bin"
	tmp := dir + "/." + name + "." + randHex(4)
	cmd := fmt.Sprintf("mkdir -p %s && cat > %s && chmod 755 %s && mv -f %s %s || { rm -f %s; exit 1; }",
		shq(dir), shq(tmp), shq(tmp), shq(tmp), shq(p.HelperPath(name)), shq(tmp))
	if _, err := runSSH(ctx, s, f, cmd, "-C"); err != nil {
		var se *SSHError
		if errors.As(err, &se) && se.Kind == "failed" {
			se.Kind, se.Hint = "helper", hintHelper
		}
		return err
	}
	p.cached[name] = true
	return nil
}

// SSH probes the host, uploads the helper if it is not cached, and starts it
// behind one ssh process that also forwards a local port to its Unix socket.
func SSH(ctx context.Context, s Spec, helperDir string) (Remote, error) {
	p, err := ProbeSSH(ctx, s)
	if err != nil {
		return nil, err
	}
	file, name, err := HelperFor(p, helperDir)
	if err != nil {
		return nil, err
	}
	if !p.HasHelper(name) {
		if err := InstallHelper(ctx, s, p, file, name); err != nil {
			return nil, err
		}
	}
	return StartTunnel(ctx, s, p, name)
}

type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > 8<<10 {
		t.buf = t.buf[len(t.buf)-8<<10:]
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// StartTunnel runs the cached helper over a long-lived ssh with a local port
// forward and returns a client once /ping answers through it.
func StartTunnel(ctx context.Context, s Spec, p *Probe, name string) (Remote, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	sock := "/tmp/tailbox-" + p.UID + "-" + randHex(6) + ".sock"
	token := randHex(16)
	serve := "exec " + shq(p.HelperPath(name)) + " serve --unix " + shq(sock) + " --token-stdin"
	if s.ReadOnly {
		serve += " --read-only"
	}
	serve += " -- " + shq(rootOf(s))
	args := s.sshArgs("-o", "ExitOnForwardFailure=yes", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3",
		"-L", fmt.Sprintf("127.0.0.1:%d:%s", port, sock))
	// Not CommandContext: the tunnel outlives the connect call and ends with Close.
	cmd := platform.Hide(exec.Command("ssh", append(args, serve)...))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	var stderr tail
	cmd.Stdout, cmd.Stderr = &stderr, &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// The helper reads the token from the first line, then treats EOF on stdin
	// as "the Mac is gone" and exits, removing its socket.
	io.WriteString(stdin, token+"\n")
	dead := make(chan struct{})
	var exitErr error
	go func() { exitErr = cmd.Wait(); close(dead) }()

	c := newClient(fmt.Sprintf("http://127.0.0.1:%d", port), token, "")
	c.dead = dead
	c.whyDead = func() error { return Classify(stderr.String(), exitErr) }
	c.onClose = func() error {
		stdin.Close()
		select {
		case <-dead:
		case <-time.After(3 * time.Second):
			cmd.Process.Kill()
			<-dead
		}
		return nil
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := c.Ping(pctx)
		cancel()
		if err == nil || errors.Is(err, ErrNotInitialized) {
			return c, nil
		}
		if time.Now().After(deadline) {
			c.Close()
			return nil, &SSHError{Kind: "timeout", Hint: "서버의 도우미가 10초 안에 응답하지 않았어요. 다시 시도하세요.", Detail: lastLines(stderr.String(), 3)}
		}
		select {
		case <-dead:
			c.Close()
			return nil, c.whyDead()
		case <-ctx.Done():
			c.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// ResolveSSH asks ssh for the effective host name and port after ~/.ssh/config.
func ResolveSSH(ctx context.Context, s Spec) (host string, port int, err error) {
	args := s.sshArgs()
	cmd := platform.Hide(exec.CommandContext(ctx, "ssh", append([]string{"-G"}, args...)...))
	out, err := cmd.Output()
	if err != nil {
		return "", 0, err
	}
	port = 22
	for _, l := range strings.Split(string(out), "\n") {
		k, v, _ := strings.Cut(l, " ")
		switch k {
		case "hostname":
			host = v
		case "port":
			port, _ = strconv.Atoi(v)
		}
	}
	return host, port, nil
}
