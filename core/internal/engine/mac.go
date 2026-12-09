package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"tailbox/internal/remote"
)

// open reveals a folder (or a file, selected) in Finder, but only under a
// drive's local root or the share folder.
func (e *Engine) open(r *http.Request) (any, error) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decode(r, &body); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(expandHome(body.Path)))
	if err != nil {
		return nil, notFound("그 폴더가 없어요: " + body.Path)
	}
	e.mu.Lock()
	roots := []string{}
	for _, dc := range e.cfg.Drives {
		roots = append(roots, dc.Local)
	}
	if e.cfg.Share.Folder != "" {
		roots = append(roots, expandHome(e.cfg.Share.Folder))
	}
	e.mu.Unlock()
	for _, root := range roots {
		if rr, err := filepath.EvalSymlinks(root); err == nil && within(real, rr) {
			return map[string]bool{"ok": true}, openInFinder(r.Context(), real)
		}
	}
	return nil, &httpError{403, "forbidden", errors.New("드라이브나 공유 폴더 안의 경로만 열 수 있어요")}
}

// openInFinder opens a folder; anything else (a file, an .app) is only revealed, never launched.
func openInFinder(ctx context.Context, p string) error {
	args := []string{"-R", p}
	if st, err := os.Stat(p); err == nil && st.IsDir() && !strings.HasSuffix(p, ".app") {
		args = []string{p}
	}
	return exec.CommandContext(ctx, "open", args...).Run()
}

func (e *Engine) pickFolder(r *http.Request) (any, error) {
	script := []string{
		"-e", "activate",
		"-e", `POSIX path of (choose folder with prompt "TailBox에서 쓸 폴더를 고르세요" default location (path to home folder))`,
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(r.Context(), "osascript", script...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "-128") { // User canceled.
			return map[string]bool{"cancelled": true}, nil
		}
		return nil, fmt.Errorf("폴더 선택 창을 열지 못했어요: %s", strings.TrimSpace(stderr.String()))
	}
	p := strings.TrimSpace(string(out))
	if p != "/" {
		p = strings.TrimSuffix(p, "/")
	}
	return map[string]string{"path": p}, nil
}

var pubKeyRe = regexp.MustCompile(`^ssh-ed25519 [A-Za-z0-9+/=]+( [A-Za-z0-9@._-]+)?$`)

// installKey makes ~/.ssh/tailbox_ed25519 if needed and appends its public key
// to the server's authorized_keys, logging in once with the password. The
// password reaches only that one ssh child, through `tailbox askpass` and an
// environment variable; it is never logged or stored.
func (e *Engine) installKey(r *http.Request) (any, error) {
	var body struct {
		Host     string `json:"host"`
		Port     int    `json:"port"`
		User     string `json:"user"`
		Password string `json:"password"`
	}
	if err := decode(r, &body); err != nil {
		return nil, err
	}
	if body.Host == "" || strings.HasPrefix(body.Host, "-") || body.Password == "" {
		return nil, badRequest("서버 주소와 비밀번호를 입력하세요")
	}
	key := filepath.Join(homeDir(), ".ssh", "tailbox_ed25519")
	if _, err := os.Stat(key); err != nil {
		os.MkdirAll(filepath.Dir(key), 0o700)
		if out, err := exec.CommandContext(r.Context(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "tailbox@"+Hostname(), "-f", key).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("SSH 키를 만들지 못했어요: %s", strings.TrimSpace(string(out)))
		}
	}
	pubB, err := os.ReadFile(key + ".pub")
	if err != nil {
		return nil, err
	}
	pub := strings.TrimSpace(string(pubB))
	if !pubKeyRe.MatchString(pub) {
		return nil, fmt.Errorf("%s.pub 형식이 이상해요", key)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string{
		"-o", "StrictHostKeyChecking=accept-new", "-o", "ConnectTimeout=10",
		"-o", "PubkeyAuthentication=no", "-o", "PreferredAuthentications=password,keyboard-interactive",
		"-o", "NumberOfPasswordPrompts=1",
	}
	if body.Port != 0 {
		args = append(args, "-p", strconv.Itoa(body.Port))
	}
	if body.User != "" {
		args = append(args, "-l", body.User)
	}
	q := "'" + pub + "'"
	script := "umask 077; mkdir -p ~/.ssh && touch ~/.ssh/authorized_keys && { grep -qxF " + q + " ~/.ssh/authorized_keys || echo " + q + " >> ~/.ssh/authorized_keys; }"
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", append(args, "--", body.Host, script)...)
	cmd.Env = append(os.Environ(),
		"SSH_ASKPASS="+exe, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0",
		"TAILBOX_ASKPASS=1", "TAILBOX_ASKPASS_PASSWORD="+body.Password,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		se := remote.Classify(stderr.String(), err)
		if se.Kind == "auth" {
			se.Hint = "비밀번호가 맞지 않거나, 이 서버는 비밀번호 로그인을 막아 두었어요."
		}
		return nil, se
	}
	spec := remote.Spec{Kind: "ssh", Host: body.Host, Port: body.Port, User: body.User, IdentityFile: "~/.ssh/tailbox_ed25519"}
	if _, err := remote.ProbeSSH(ctx, spec); err != nil {
		return nil, err
	}
	e.log.add("", "info", "SSH 키를 "+body.Host+"에 등록했어요")
	return spec, nil
}
