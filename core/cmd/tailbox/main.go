package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"tailbox/internal/engine"
	"tailbox/internal/remote"
	"tailbox/internal/server"
	"tailbox/internal/syncer"
	"tailbox/internal/tree"
)

var version = "dev"

const usage = `TailBox: 서버나 다른 컴퓨터의 폴더를 이 컴퓨터의 폴더와 양방향 동기화합니다.
TailBox keeps a local folder in two-way sync with a folder on a server or another computer.

사용법 / Usage:
  tailbox sync LOCAL REMOTE [--once] [--yes]   동기화 (Ctrl-C로 멈춤) / sync until Ctrl-C
  tailbox ls   REMOTE                          폴더 내용 보기 / list a remote folder
  tailbox get  REMOTE [LOCAL]                  파일 받기 / download a file
  tailbox put  LOCAL REMOTE [--init]           파일 올리기 / upload a file
  tailbox speedtest REMOTE                     속도 측정 / measure throughput
  tailbox share ROOT [--port 10443] [--allow-user LOGIN]...
                                               이 폴더를 tailnet에 공유 / share a folder on the tailnet
               [--public]                      TAILBOX_PUBLIC_PASSWORD로 인터넷 링크도 열기 (내려받기 전용)
                                               also open a download-only internet link
  tailbox serve [--port N | --unix PATH] [--token-stdin] [--read-only]
                [--tailscale-identity --allow-user LOGIN] ROOT
                                               드라이브 서버 (보통 직접 쓰지 않음) / drive server
  tailbox app  --listen ADDR                   앱용 엔진 / engine for the desktop app
  tailbox version

REMOTE:
  host:/abs/path            ~/.ssh/config 별칭 또는 [user@]host (scp와 같음)
  ssh://[user@]host[:port]/abs/path
  https://peer.tailnet.ts.net:10443[/path]    tailbox share로 공유된 컴퓨터
  http://127.0.0.1:N[/path]                   tailbox serve --port N (TAILBOX_TOKEN을 양쪽에 똑같이)

  ls/get/put에서 경로는 파일이나 폴더 자체입니다. put의 대상이 '/'로 끝나면 그 폴더 안에 같은 이름으로 올립니다.
  For ls/get/put the path names the file or folder itself; a put target ending in '/' keeps the local name.

진행 상황은 stderr로 나옵니다. MB/s는 초당 10^6 바이트입니다.
Progress goes to stderr. MB/s means 10^6 bytes per second.
`

func main() {
	remote.Version = version
	if os.Getenv("TAILBOX_ASKPASS") == "1" { // ssh runs SSH_ASKPASS with only the prompt as argument
		if err := cmdAskpass(os.Args[1:]); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 2 {
		if startShell() {
			return
		}
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmds := map[string]func([]string) error{
		"serve": cmdServe, "share": cmdShare, "sync": cmdSync, "ls": cmdLs, "get": cmdGet,
		"put": cmdPut, "speedtest": cmdSpeedtest, "app": cmdApp, "askpass": cmdAskpass,
		"version": func([]string) error { fmt.Println("tailbox", version); return nil },
	}
	name := os.Args[1]
	run, ok := cmds[name]
	if !ok {
		if name != "help" && name != "-h" && name != "--help" {
			fmt.Fprintf(os.Stderr, "알 수 없는 명령 / unknown command: %s\n\n", name)
		}
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err := run(os.Args[2:]); err != nil {
		fmt.Fprintf(os.Stderr, "tailbox %s: %v\n", name, err)
		os.Exit(1)
	}
}

func parse(fs *flag.FlagSet, args []string, nPos int, what string) []string {
	var tail []string
	for i, a := range args {
		if a == "--" {
			args, tail = args[:i], args[i+1:]
			break
		}
	}
	var pos []string
	for {
		fs.Parse(args)
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	pos = append(pos, tail...)
	if nPos >= 0 && len(pos) != nPos {
		fmt.Fprintf(os.Stderr, "사용법 / usage: tailbox %s %s\n", fs.Name(), what)
		os.Exit(2)
	}
	return pos
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	port := fs.Int("port", 0, "listen on 127.0.0.1:N")
	unixPath := fs.String("unix", "", "listen on a Unix socket (mode 0600, removed on exit)")
	tokenStdin := fs.Bool("token-stdin", false, "read the bearer token from the first stdin line; exit when stdin closes")
	identity := fs.Bool("tailscale-identity", false, "accept Tailscale-User-Login from loopback (behind tailscale serve)")
	readOnly := fs.Bool("read-only", false, "browse only: write nothing, need no .tailbox/id")
	var allow multi
	fs.Var(&allow, "allow-user", "Tailscale login allowed with --tailscale-identity (repeatable, * = anyone)")
	root := parse(fs, args, 1, "[--port N | --unix PATH] [--token-stdin] ROOT")[0]

	in := bufio.NewReader(os.Stdin)
	token := os.Getenv("TAILBOX_TOKEN")
	if *tokenStdin {
		line, err := in.ReadString('\n')
		if err != nil {
			return fmt.Errorf("reading token from stdin: %w", err)
		}
		token = strings.TrimSpace(line)
	}
	if token == "" && !*identity {
		token = randToken()
		fmt.Fprintln(os.Stderr, "token:", token)
	}
	srv, err := server.New(server.Config{Root: root, Token: token, Identity: *identity, Allow: allow, ReadOnly: *readOnly, Version: version, Settle: 2 * time.Second})
	if err != nil {
		return err
	}
	defer srv.Close()

	var ln net.Listener
	if *unixPath != "" {
		old := umask(0o177)
		ln, err = net.Listen("unix", *unixPath)
		umask(old)
		if err == nil {
			defer os.Remove(*unixPath)
			err = os.Chmod(*unixPath, 0o600)
		}
	} else {
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	}
	if err != nil {
		return err
	}
	ctx, stop := signalContext()
	defer stop()
	if *tokenStdin {
		go func() {
			io.Copy(io.Discard, in)
			stop()
		}()
	}
	hs := &http.Server{Handler: srv, ReadHeaderTimeout: 30 * time.Second}
	go hs.Serve(ln)
	fmt.Fprintf(os.Stderr, "serving %s on %s\n", srv.Root(), ln.Addr())
	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hs.Shutdown(sctx)
	return nil
}

const publicPasswordEnv = "TAILBOX_PUBLIC_PASSWORD"

func cmdShare(args []string) error {
	fs := flag.NewFlagSet("share", flag.ExitOnError)
	port := fs.Int("port", 10443, "HTTPS port on this machine's tailnet name")
	var allow multi
	fs.Var(&allow, "allow-user", "Tailscale login allowed in (repeatable, * = anyone; default: this machine's owner)")
	public := fs.Bool("public", false, "also open a read-only, password-protected link on the internet through Funnel; the password comes from "+publicPasswordEnv)
	root := parse(fs, args, 1, "ROOT [--port 10443] [--allow-user LOGIN] [--public]")[0]
	opt := engine.StartOptions{Folder: root, Port: *port, Allow: allow, Version: version, Init: true}
	if *public {
		var err error
		if opt.Password, err = engine.NewPublicPassword(os.Getenv(publicPasswordEnv)); err != nil {
			return fmt.Errorf("%s: %w", publicPasswordEnv, err)
		}
	}
	ctx, stop := signalContext()
	defer stop()
	sh, err := engine.StartShare(ctx, opt)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "공유 중 / sharing %s\n  %s\n  허용 / allowed: %s\n", root, sh.URL, strings.Join(sh.Allow, ", "))
	if sh.PublicURL != "" {
		fmt.Fprintf(os.Stderr, "  공개 링크 (내려받기 전용, 비밀번호 필요) / public link (download only, password): %s\n", sh.PublicURL)
	}
	if sh.PublicErr != "" {
		fmt.Fprintf(os.Stderr, "  공개 링크를 열지 못했어요 / public link failed: %s\n", sh.PublicErr)
	}
	fmt.Fprintln(os.Stderr, "Ctrl-C로 끝냅니다 / Ctrl-C to stop.")
	<-ctx.Done()
	return sh.Stop(context.Background())
}

// parseRemote reads REMOTE. A URL reaching a plain `tailbox serve` takes its
// token from TAILBOX_TOKEN, as serve does.
func parseRemote(arg string) (remote.Spec, error) {
	sp, err := remote.ParseSpec(arg)
	if sp.Kind == "tailscale" {
		sp.Token = os.Getenv("TAILBOX_TOKEN")
	}
	return sp, err
}

func target(arg string) (remote.Spec, string, error) {
	sp, err := parseRemote(arg)
	if err != nil {
		return sp, "", err
	}
	if sp.Kind == "tailscale" {
		p, err := tree.Clean(sp.Path)
		sp.Path = "/"
		return sp, p, err
	}
	dir, file := path.Split(sp.Path)
	sp.Path = dir
	return sp, file, nil
}

func connect(ctx context.Context, sp remote.Spec) (remote.Remote, error) {
	fmt.Fprintf(os.Stderr, "연결 중 / connecting to %s ...\n", sp)
	return remote.Connect(ctx, sp, os.Getenv("TAILBOX_HELPERS"))
}

func cmdLs(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ExitOnError)
	arg := parse(fs, args, 1, "REMOTE")[0]
	ctx, stop := signalContext()
	defer stop()
	sp, err := parseRemote(arg)
	if err != nil {
		return err
	}
	dir := ""
	if sp.Kind == "tailscale" {
		dir, sp.Path = sp.Path, "/"
		if dir, err = tree.Clean(dir); err != nil {
			return err
		}
	}
	sp.ReadOnly = true
	r, err := connect(ctx, sp)
	if err != nil {
		return err
	}
	defer r.Close()
	ents, err := r.List(ctx, dir)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	for _, e := range ents {
		name, size, when := e.Name, "-", ""
		if e.Kind == tree.Dir {
			name += "/"
		} else {
			size, when = humanBytes(e.Size), time.Unix(0, e.Mtime).Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%s\t%s\t  %s\n", size, when, name)
	}
	return tw.Flush()
}

func cmdGet(args []string) error {
	fs := flag.NewFlagSet("get", flag.ExitOnError)
	pos := parse(fs, args, -1, "REMOTE [LOCAL]")
	if len(pos) < 1 || len(pos) > 2 {
		fmt.Fprintln(os.Stderr, "사용법 / usage: tailbox get REMOTE [LOCAL]")
		os.Exit(2)
	}
	ctx, stop := signalContext()
	defer stop()
	sp, name, err := target(pos[0])
	if err != nil || name == "" {
		return cmpErr(err, "REMOTE must name a file")
	}
	local := path.Base(name)
	if len(pos) == 2 {
		local = pos[1]
		if st, err := os.Stat(local); err == nil && st.IsDir() {
			local = filepath.Join(local, path.Base(name))
		}
	}
	sp.ReadOnly = true
	r, err := connect(ctx, sp)
	if err != nil {
		return err
	}
	defer r.Close()
	tmp := filepath.Join(filepath.Dir(local), "."+filepath.Base(local)+"."+randToken()[:8]+".tbpart")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	p := newProgress("받는 중 / down "+name, sizeOf(ctx, r, name))
	e, err := r.Download(ctx, name, f, p.add)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	mt := time.Unix(0, e.Mtime)
	os.Chtimes(tmp, mt, mt)
	if err := os.Rename(tmp, local); err != nil {
		return err
	}
	p.done(e.Size)
	return nil
}

func sizeOf(ctx context.Context, r remote.Remote, name string) int64 {
	dir, base := path.Split(name)
	ents, _ := r.List(ctx, strings.TrimSuffix(dir, "/"))
	for _, e := range ents {
		if e.Name == base {
			return e.Size
		}
	}
	return 0
}

func cmdPut(args []string) error {
	fs := flag.NewFlagSet("put", flag.ExitOnError)
	initRoot := fs.Bool("init", false, "make the target folder a TailBox folder first (.tailbox/id)")
	pos := parse(fs, args, 2, "LOCAL REMOTE [--init]")
	ctx, stop := signalContext()
	defer stop()
	f, err := os.Open(pos[0])
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return cmpErr(err, pos[0]+" is not a file")
	}
	sp, name, err := target(pos[1])
	if err != nil {
		return err
	}
	if name == "" {
		name = filepath.Base(pos[0])
	}
	if name, err = tree.Clean(name); err != nil {
		return err
	}
	r, err := connect(ctx, sp)
	if err != nil {
		return err
	}
	defer r.Close()
	if *initRoot {
		if _, err := r.Init(ctx); err != nil {
			return err
		}
	}
	p := newProgress("올리는 중 / up "+name, st.Size())
	e, err := r.Upload(ctx, name, st.ModTime().UnixNano(), f, st.Size(), "", p.add)
	if errors.Is(err, remote.ErrNotInitialized) {
		return fmt.Errorf("%w\n  이 서버 폴더는 아직 TailBox 폴더가 아니에요. 처음 한 번은 --init을 붙이세요.\n  This server folder is not a TailBox folder yet; add --init the first time", err)
	}
	if err != nil {
		return err
	}
	p.done(e.Size)
	return nil
}

func cmdSpeedtest(args []string) error {
	fs := flag.NewFlagSet("speedtest", flag.ExitOnError)
	mib := fs.Int("mib", 16, "MiB to send each way")
	arg := parse(fs, args, 1, "REMOTE [--mib 16]")[0]
	ctx, stop := signalContext()
	defer stop()
	sp, err := parseRemote(arg)
	if err != nil {
		return err
	}
	sp.ReadOnly = true
	r, err := connect(ctx, sp)
	if err != nil {
		return err
	}
	defer r.Close()
	res, err := engine.Speedtest(ctx, r, sp, int64(*mib)<<20)
	if err != nil {
		return err
	}
	fmt.Printf("왕복 / RTT      %.1f ms\n받기 / down     %.1f MB/s\n올리기 / up     %.1f MB/s\n경로 / path     %s %s\n\n%s\n",
		res.RTTms, res.DownMBps, res.UpMBps, res.Path, res.ViaIP, res.Verdict)
	return nil
}

func cmdApp(args []string) error {
	fs := flag.NewFlagSet("app", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:0", "address for the control API (keep it on loopback)")
	helpers := fs.String("helpers", "", "folder with tailbox-linux-amd64 etc. for SSH hosts (default: next to this binary)")
	parse(fs, args, 0, "--listen ADDR")
	ctx, stop := signalContext()
	defer stop()
	return engine.Run(ctx, engine.Options{
		Listen: *listen, HelperDir: *helpers, Version: version, Stdin: os.Stdin, Ready: os.Stdout,
	})
}

func cmdSync(args []string) error {
	fs := flag.NewFlagSet("sync", flag.ExitOnError)
	once := fs.Bool("once", false, "run one cycle and exit")
	yes := fs.Bool("yes", false, "carry out large deletions without asking")
	pos := parse(fs, args, 2, "LOCAL REMOTE [--once] [--yes]")
	sp, err := parseRemote(pos[1])
	if err != nil {
		return err
	}
	local, err := filepath.Abs(pos[0])
	if err != nil {
		return err
	}
	ctx, stop := signalContext()
	defer stop()
	statePath := filepath.Join(engine.DefaultConfigDir(), "state", "cli-"+stateKey(local, sp.String())+".json")
	helpers := os.Getenv("TAILBOX_HELPERS")
	if _, err := os.Stat(statePath); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(local, 0o755); err != nil {
			return err
		}
		if err := remote.EnsureRoot(ctx, sp); err != nil {
			return err
		}
		r, err := connect(ctx, sp)
		if err != nil {
			return err
		}
		_, err = r.Init(ctx)
		r.Close()
		if err != nil {
			return err
		}
	}
	s := syncer.New(syncer.Config{
		Local: local, StatePath: statePath, Hostname: engine.Hostname(), LocalRescan: 3 * time.Second,
		Connect:            func(ctx context.Context) (remote.Remote, error) { return remote.Connect(ctx, sp, helpers) },
		Log:                func(level, msg string) { fmt.Fprintf(os.Stderr, "%s %s\n", time.Now().Format("15:04:05"), msg) },
		AutoConfirmDeletes: *yes,
	})
	fmt.Fprintf(os.Stderr, "동기화 / syncing %s <-> %s\n", local, sp)
	if *once {
		err := s.Once(ctx)
		if pd := s.Status().PendingDeletes; err == nil && pd != nil {
			s.ConfirmDeletes(askDeletes(pd))
			err = s.Once(ctx)
		}
		return err
	}
	go func() {
		asked := false
		for ctx.Err() == nil {
			time.Sleep(time.Second)
			st := s.Status()
			if st.PendingDeletes == nil {
				asked = false
			} else if !asked {
				asked = true
				s.ConfirmDeletes(askDeletes(st.PendingDeletes))
			}
		}
	}()
	s.Run(ctx)
	return nil
}

func askDeletes(pd *syncer.PendingDeletes) bool {
	side := map[string]string{"local": "이 컴퓨터", "remote": "서버"}[pd.Side]
	fmt.Fprintf(os.Stderr, "\n%s에서 파일 %d개를 지우려고 해요. 진행할까요? / Delete %d files on the %s side? [y/N] ", side, pd.Count, pd.Count, pd.Side)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y")
}

func stateKey(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:6])
}

func cmdAskpass(args []string) error {
	prompt := strings.Join(args, " ")
	if strings.Contains(prompt, "yes/no") {
		fmt.Println("no")
		return nil
	}
	pw, ok := os.LookupEnv("TAILBOX_ASKPASS_PASSWORD")
	if !ok {
		return errors.New("no password available")
	}
	fmt.Println(pw)
	return nil
}

func cmpErr(err error, msg string) error {
	if err != nil {
		return err
	}
	return errors.New(msg)
}

func randToken() string { return rand.Text() }

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	d, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		d *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(d), "KMGTPE"[exp])
}

type progress struct {
	label       string
	total, sent int64
	start, last time.Time
}

func newProgress(label string, total int64) *progress {
	return &progress{label: label, total: total, start: time.Now()}
}

func (p *progress) add(n int64) {
	p.sent += n
	if time.Since(p.last) < 250*time.Millisecond {
		return
	}
	p.last = time.Now()
	rate := float64(p.sent) / time.Since(p.start).Seconds() / 1e6
	if p.total > 0 {
		fmt.Fprintf(os.Stderr, "\r%s  %3.0f%%  %s  %.1f MB/s   ", p.label, 100*float64(p.sent)/float64(p.total), humanBytes(p.sent), rate)
	} else {
		fmt.Fprintf(os.Stderr, "\r%s  %s  %.1f MB/s   ", p.label, humanBytes(p.sent), rate)
	}
}

func (p *progress) done(size int64) {
	d := time.Since(p.start)
	fmt.Fprintf(os.Stderr, "\r%s  %s in %.2f s (%.2f MB/s)          \n", p.label, humanBytes(size), d.Seconds(), float64(size)/d.Seconds()/1e6)
}
