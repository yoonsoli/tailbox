package winshell

import (
	"context"
	"debug/pe"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"tailbox/internal/engine"
)

// icons/<taskbar>-<state>.ico: a white glyph for a dark taskbar, a black one
// for a light taskbar, rendered by macos/make-icon.swift.
//
//go:embed icons/*.ico
var iconFS embed.FS

const className = "TailBoxShell"

// IsGUI reports whether this executable was linked as a Windows GUI program
// (-H windowsgui): TailBox.exe, as opposed to the console tailbox-cli.exe.
func IsGUI() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	f, err := pe.Open(exe)
	if err != nil {
		return false
	}
	defer f.Close()
	switch h := f.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		return h.Subsystem == pe.IMAGE_SUBSYSTEM_WINDOWS_GUI
	case *pe.OptionalHeader32:
		return h.Subsystem == pe.IMAGE_SUBSYSTEM_WINDOWS_GUI
	}
	return false
}

type shell struct {
	url, origin, token string // url carries the token and opens the console
	hwnd               uintptr
	taskbarCreated     uintptr
	icons              [2][3]uintptr // [light taskbar][Overall]
	shown              string
	client             http.Client
	edgePID            uint32
	edgeAt             time.Time

	mu sync.Mutex
	st *status
}

// the receives window messages; a process has one shell.
var the *shell

// readyLine receives the engine's TAILBOX_READY line.
type readyLine chan string

func (c readyLine) Write(p []byte) (int, error) {
	c <- strings.TrimSpace(strings.TrimPrefix(string(p), "TAILBOX_READY "))
	return len(p), nil
}

// Run is the tray app: the engine in this process, a notification-area icon,
// and the console in an Edge app window. It returns when the user quits.
//
// ponytail: there is no folder watcher, so a local edit waits for the engine's
// 10 s rescan; add ReadDirectoryChangesW and POST /api/drives/{id}/sync if
// that feels slow.
func Run(version string) error {
	runtime.LockOSThread() // window messages arrive on the thread that made the window
	if _, err := windows.CreateMutex(nil, false, u16(`Local\TailBox`)); errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		showRunning()
		return nil
	}
	cache, _ := os.UserCacheDir() // %LocalAppData%
	logPath := filepath.Join(cache, "TailBox", "engine.log")
	if f := openLog(logPath); f != nil {
		os.Stderr = f // the engine logs to os.Stderr
		debug.SetCrashOutput(f, debug.CrashOptions{})
		defer f.Close()
	}
	fmt.Fprintf(os.Stderr, "=== TailBox %s engine start %s ===\n", version, time.Now().Format(time.RFC3339))

	s := &shell{client: http.Client{Timeout: 5 * time.Second}}
	the = s
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, stopped := make(readyLine, 1), make(chan error, 1)
	go func() {
		stopped <- engine.Run(ctx, engine.Options{Listen: "127.0.0.1:0", Version: version, Ready: ready})
	}()
	select {
	case s.url = <-ready:
	case err := <-stopped:
		return fail(fmt.Errorf("TailBox 엔진을 시작하지 못했습니다.\n\n%v\n\n로그: %s", err, logPath))
	case <-time.After(20 * time.Second):
		return fail(fmt.Errorf("TailBox 엔진이 20초 안에 준비되지 않았습니다.\n\n로그: %s", logPath))
	}
	u, _ := url.Parse(s.url)
	s.origin, s.token = u.Scheme+"://"+u.Host, u.Query().Get("t")
	// For the smoke test. Whoever can set this process's environment can
	// already read its memory, so the token gains no new reader.
	if p := os.Getenv("TAILBOX_READY_FILE"); p != "" {
		os.WriteFile(p, []byte(s.url), 0o600)
	}

	s.taskbarCreated = call(pRegisterWindowMessage, uintptr(unsafe.Pointer(u16("TaskbarCreated"))))
	hwnd, err := newWindow(className, wndProc)
	if err != nil {
		return fail(fmt.Errorf("알림 영역 아이콘을 만들지 못했습니다: %v", err))
	}
	s.hwnd = hwnd
	s.loadIcons()
	trayIcon(nimAdd, s.hwnd, s.icon(nil), "TailBox")
	go s.poll(ctx)
	s.openConsole()
	loop()

	for _, w := range windowsOf(s.edgePID) {
		post(uintptr(w), wmClose)
	}
	cancel()
	select {
	case <-stopped:
		fmt.Fprintln(os.Stderr, "=== engine stopped ===")
	case <-time.After(30 * time.Second): // a share waits on tailscale serve off
		fmt.Fprintln(os.Stderr, "=== engine did not stop within 30 s ===")
	}
	return nil
}

func fail(err error) error {
	windows.MessageBox(0, u16(err.Error()), u16("TailBox"), windows.MB_ICONERROR|windows.MB_OK)
	return err
}

// showRunning asks the app that is already running to open its window.
func showRunning() {
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if h := call(pFindWindow, uintptr(unsafe.Pointer(u16(className))), 0); h != 0 {
			call(pAllowSetForegroundWindow, asfwAny)
			post(h, msgOpen)
			return
		}
	}
}

// openLog appends to the engine log, first moving one over 5 MB to engine.log.1.
func openLog(p string) *os.File {
	os.MkdirAll(filepath.Dir(p), 0o755)
	if st, err := os.Stat(p); err == nil && st.Size() > 5_000_000 {
		os.Rename(p, p+".1")
	}
	f, _ := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	return f
}

func wndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	s := the
	switch {
	case msg == msgTray && (lparam&0xFFFF == ninSelect || lparam&0xFFFF == ninKeySelect):
		s.openConsole()
	case msg == msgTray && lparam&0xFFFF == wmContextMenu:
		s.menu(int(int16(wparam)), int(int16(wparam>>16)))
	case msg == msgOpen:
		s.openConsole()
	case msg == msgStatus || msg == wmSettingChange: // the taskbar may have turned light or dark
		s.render()
	case msg == s.taskbarCreated && msg != 0: // Explorer restarted and forgot the icon
		s.shown = ""
		trayIcon(nimAdd, s.hwnd, s.icon(nil), "TailBox")
		s.render()
	case msg == wmDestroy:
		trayIcon(nimDelete, hwnd, 0, "")
		call(pPostQuitMessage, 0)
	default:
		return call(pDefWindowProc, hwnd, msg, wparam, lparam)
	}
	return 0
}

func (s *shell) loadIcons() {
	size := smallIconSize()
	for i, taskbar := range []string{"dark", "light"} {
		for o, state := range []string{"idle", "syncing", "attention"} {
			b, _ := iconFS.ReadFile("icons/" + taskbar + "-" + state + ".ico")
			s.icons[i][o] = iconFromICO(b, size)
		}
	}
}

func (s *shell) icon(st *status) uintptr {
	light := 0
	if lightTaskbar() {
		light = 1
	}
	return s.icons[light][overall(st)]
}

func (s *shell) render() {
	s.mu.Lock()
	st := s.st
	s.mu.Unlock()
	icon, tip := s.icon(st), "TailBox · "+summary(st)
	if key := fmt.Sprint(icon, tip); key != s.shown {
		s.shown = key
		trayIcon(nimModify, s.hwnd, icon, tip)
	}
}

func (s *shell) poll(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		s.refresh()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *shell) refresh() {
	var st *status
	if resp, err := s.api("GET", "/api/status", ""); err == nil {
		if resp.StatusCode == http.StatusOK {
			st = new(status)
			if json.NewDecoder(resp.Body).Decode(st) != nil {
				st = nil
			}
		}
		resp.Body.Close()
	}
	s.mu.Lock()
	s.st = st
	s.mu.Unlock()
	post(s.hwnd, msgStatus)
}

func (s *shell) api(method, path, body string) (*http.Response, error) {
	req, err := http.NewRequest(method, s.origin+path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	return s.client.Do(req)
}

const (
	cmdOpen = iota + 1
	cmdPause
	cmdLogin
	cmdQuit
	cmdDrive // + drive index
)

func (s *shell) menu(x, y int) {
	s.mu.Lock()
	st := s.st
	s.mu.Unlock()
	items := []menuItem{{text: summary(st), flags: mfGrayed}, {}, {id: cmdOpen, text: "TailBox 열기"}}
	var drives []driveStatus
	if st != nil {
		drives = st.Drives
	}
	if len(drives) > 0 {
		items = append(items, menuItem{})
		for i, d := range drives {
			items = append(items, menuItem{id: cmdDrive + i, text: "탐색기에서 열기: " + d.Name})
		}
		pause := menuItem{id: cmdPause, text: "모두 일시정지"}
		if allPaused(st) {
			pause.text = "모두 재개"
		}
		items = append(items, menuItem{}, pause)
	}
	login := menuItem{id: cmdLogin, text: "로그인 시 자동 실행"}
	if runAtLogin() {
		login.flags = mfChecked
	}
	items = append(items, menuItem{}, login, menuItem{}, menuItem{id: cmdQuit, text: "TailBox 종료"})

	switch id := popup(s.hwnd, items, x, y); {
	case id == cmdOpen:
		s.openConsole()
	case id == cmdPause:
		go s.pauseAll(drives, !allPaused(st))
	case id == cmdLogin:
		if err := setRunAtLogin(!runAtLogin()); err != nil {
			windows.MessageBox(windows.HWND(s.hwnd), u16("로그인 시 자동 실행을 바꾸지 못했습니다: "+err.Error()), u16("TailBox"), windows.MB_ICONERROR)
		}
	case id == cmdQuit:
		call(pDestroyWindow, s.hwnd)
	case id >= cmdDrive && id < cmdDrive+len(drives):
		windows.ShellExecute(0, u16("open"), u16(drives[id-cmdDrive].Local), nil, nil, windows.SW_SHOWNORMAL)
	}
}

func (s *shell) pauseAll(drives []driveStatus, paused bool) {
	for _, d := range drives {
		if resp, err := s.api("PATCH", "/api/drives/"+url.PathEscape(d.ID), fmt.Sprintf(`{"paused":%t}`, paused)); err == nil {
			resp.Body.Close()
		}
	}
	s.refresh()
}

// openConsole brings the console's Edge window forward, or opens one.
//
// ponytail: the window is found through the Edge process this shell started,
// so an Edge window left behind by a crashed shell is not reused.
func (s *shell) openConsole() {
	if s.edgePID != 0 {
		if ws := windowsOf(s.edgePID); len(ws) > 0 {
			focus(ws[0])
			return
		}
		if time.Since(s.edgeAt) < 5*time.Second { // still opening; a double click must not open two
			return
		}
	}
	cache, _ := os.UserCacheDir()
	if edge := findEdge(); edge != "" {
		cmd := exec.Command(edge, "--app="+s.url, "--user-data-dir="+filepath.Join(cache, "TailBox", "edge"),
			"--no-first-run", "--no-default-browser-check", "--disable-sync", "--lang=ko", "--window-size=1040,700")
		if cmd.Start() == nil {
			s.edgePID, s.edgeAt = uint32(cmd.Process.Pid), time.Now()
			go cmd.Wait()
			return
		}
	}
	windows.ShellExecute(0, u16("open"), u16(s.url), nil, nil, windows.SW_SHOWNORMAL)
}

func findEdge() string {
	for _, dir := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
		if p := filepath.Join(dir, `Microsoft\Edge\Application\msedge.exe`); dir != "" && exists(p) {
			return p
		}
	}
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		k, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		p, _, err := k.GetStringValue("")
		k.Close()
		if err == nil && exists(p) {
			return p
		}
	}
	return ""
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

const (
	runKey   = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue = "TailBox"
)

// launchCommand is what the Run key starts at login: this executable.
func launchCommand() string {
	exe, _ := os.Executable()
	return `"` + exe + `"`
}

func runAtLogin() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(runValue)
	return err == nil && strings.EqualFold(v, launchCommand())
}

func setRunAtLogin(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if on {
		return k.SetStringValue(runValue, launchCommand())
	}
	if err := k.DeleteValue(runValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
