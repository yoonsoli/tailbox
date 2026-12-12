package winshell

import (
	"encoding/binary"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")

	pRegisterClassEx          = user32.NewProc("RegisterClassExW")
	pCreateWindowEx           = user32.NewProc("CreateWindowExW")
	pDefWindowProc            = user32.NewProc("DefWindowProcW")
	pDestroyWindow            = user32.NewProc("DestroyWindow")
	pGetMessage               = user32.NewProc("GetMessageW")
	pTranslateMessage         = user32.NewProc("TranslateMessage")
	pDispatchMessage          = user32.NewProc("DispatchMessageW")
	pPostMessage              = user32.NewProc("PostMessageW")
	pPostQuitMessage          = user32.NewProc("PostQuitMessage")
	pRegisterWindowMessage    = user32.NewProc("RegisterWindowMessageW")
	pFindWindow               = user32.NewProc("FindWindowW")
	pCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	pAppendMenu               = user32.NewProc("AppendMenuW")
	pTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	pDestroyMenu              = user32.NewProc("DestroyMenu")
	pSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	pAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
	pShowWindow               = user32.NewProc("ShowWindow")
	pIsIconic                 = user32.NewProc("IsIconic")
	pCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	pGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	pShellNotifyIcon          = shell32.NewProc("Shell_NotifyIconW")
)

const (
	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmSettingChange = 0x001A
	wmContextMenu   = 0x007B
	msgTray         = 0x8000 + 1 // WM_APP + n
	msgOpen         = 0x8000 + 2
	msgStatus       = 0x8000 + 3

	ninSelect    = 0x400
	ninKeySelect = 0x401

	nimAdd        = 0
	nimModify     = 1
	nimDelete     = 2
	nimSetVersion = 4
	nifMessage    = 0x1
	nifIcon       = 0x2
	nifTip        = 0x4
	nifShowTip    = 0x80

	mfGrayed    = 0x1
	mfChecked   = 0x8
	mfSeparator = 0x800

	tpmRightButton = 0x2
	tpmReturnCmd   = 0x100

	smCxSmIcon = 49
	swRestore  = 9
	asfwAny    = 0xFFFFFFFF
)

// call is p.Call without the error. Like p.Call, it keeps alive and in place
// anything converted to uintptr in its argument list.
//
//go:uintptrescapes
func call(p *windows.LazyProc, args ...uintptr) uintptr {
	r, _, _ := p.Call(args...)
	return r
}

// u16 is a NUL-terminated UTF-16 copy of s for a W function.
func u16(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", ""))
	return p
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type winMsg struct {
	HWnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       struct{ X, Y int32 }
	LPrivate uint32
}

type notifyIconData struct {
	Size            uint32
	HWnd            uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUIDItem        windows.GUID
	BalloonIcon     uintptr
}

// newWindow registers class and creates a hidden top-level window of it. A
// top-level window, unlike a message-only one, hears the TaskbarCreated
// broadcast and can be found with FindWindow by a second launch.
func newWindow(class string, proc func(hwnd, msg, wparam, lparam uintptr) uintptr) (uintptr, error) {
	var inst windows.Handle
	windows.GetModuleHandleEx(0, nil, &inst)
	wc := wndClassEx{WndProc: windows.NewCallback(proc), Instance: inst, ClassName: u16(class)}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, err := pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return 0, err
	}
	h, _, err := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(wc.ClassName)), uintptr(unsafe.Pointer(u16("TailBox"))), 0, 0, 0, 0, 0, 0, 0, uintptr(inst), 0)
	if h == 0 {
		return 0, err
	}
	return h, nil
}

// loop dispatches messages until WM_QUIT.
func loop() {
	var m winMsg
	for int32(call(pGetMessage, uintptr(unsafe.Pointer(&m)), 0, 0, 0)) > 0 {
		call(pTranslateMessage, uintptr(unsafe.Pointer(&m)))
		call(pDispatchMessage, uintptr(unsafe.Pointer(&m)))
	}
}

func post(hwnd, msg uintptr) { call(pPostMessage, hwnd, msg, 0, 0) }

// trayIcon adds, changes or removes the notification-area icon.
func trayIcon(op, hwnd, icon uintptr, tip string) {
	d := notifyIconData{HWnd: hwnd, ID: 1, Flags: nifMessage | nifIcon | nifTip | nifShowTip, CallbackMessage: msgTray, Icon: icon}
	d.Size = uint32(unsafe.Sizeof(d))
	t, _ := windows.UTF16FromString(tip)
	copy(d.Tip[:len(d.Tip)-1], t)
	call(pShellNotifyIcon, op, uintptr(unsafe.Pointer(&d)))
	if op == nimAdd {
		d.Version = 4 // NOTIFYICON_VERSION_4: keyboard selection and WM_CONTEXTMENU with anchor coordinates
		call(pShellNotifyIcon, nimSetVersion, uintptr(unsafe.Pointer(&d)))
	}
}

type menuItem struct {
	id    int // 0 with no text is a separator
	text  string
	flags uintptr
}

// popup shows a menu at x, y and returns the chosen id, 0 if none.
func popup(hwnd uintptr, items []menuItem, x, y int) int {
	m := call(pCreatePopupMenu)
	defer call(pDestroyMenu, m)
	for _, it := range items {
		if it.text == "" {
			call(pAppendMenu, m, mfSeparator, 0, 0)
			continue
		}
		call(pAppendMenu, m, it.flags, uintptr(it.id), uintptr(unsafe.Pointer(u16(strings.ReplaceAll(it.text, "&", "&&")))))
	}
	// Without these two calls the menu would not close when the user clicks elsewhere.
	call(pSetForegroundWindow, hwnd)
	id := call(pTrackPopupMenu, m, tpmRightButton|tpmReturnCmd, uintptr(x), uintptr(y), 0, hwnd, 0)
	post(hwnd, wmNull)
	return int(id)
}

// iconFromICO makes an icon of the frame in an .ico (PNG frames, as
// macos/make-icon.swift writes them) closest to size pixels: the smallest at
// least that big, else the biggest.
func iconFromICO(ico []byte, size int) uintptr {
	var best []byte
	bestPx := 0
	for i := range int(binary.LittleEndian.Uint16(ico[4:])) {
		e := ico[6+16*i:]
		px := int(e[0])
		if px == 0 {
			px = 256
		}
		if best == nil || closer(px, bestPx, size) {
			off, n := binary.LittleEndian.Uint32(e[12:]), binary.LittleEndian.Uint32(e[8:])
			best, bestPx = ico[off:off+n], px
		}
	}
	return call(pCreateIconFromResourceEx, uintptr(unsafe.Pointer(&best[0])), uintptr(len(best)), 1, 0x00030000, uintptr(size), uintptr(size), 0)
}

// closer reports whether a frame of px pixels suits size better than one of than pixels.
func closer(px, than, size int) bool {
	if (px >= size) != (than >= size) {
		return px >= size
	}
	if px >= size {
		return px < than
	}
	return px > than
}

func smallIconSize() int { return int(call(pGetSystemMetrics, smCxSmIcon)) }

// lightTaskbar reports whether Windows draws the taskbar light (the Windows 11 default).
func lightTaskbar() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("SystemUsesLightTheme")
	return err == nil && v == 1
}

var (
	visibleOf   uint32
	visibleWins []windows.HWND
	enumVisible = windows.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		var pid uint32
		windows.GetWindowThreadProcessId(h, &pid)
		if pid == visibleOf && windows.IsWindowVisible(h) {
			visibleWins = append(visibleWins, h)
		}
		return 1
	})
)

// windowsOf lists the visible top-level windows of process pid. UI thread only.
func windowsOf(pid uint32) []windows.HWND {
	visibleOf, visibleWins = pid, nil
	windows.EnumWindows(enumVisible, nil)
	return visibleWins
}

func focus(h windows.HWND) {
	if call(pIsIconic, uintptr(h)) != 0 {
		call(pShowWindow, uintptr(h), swRestore)
	}
	call(pSetForegroundWindow, uintptr(h))
}
