package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
	"wt-overlay/internal/release"
)

var user32 = windows.NewLazySystemDLL("user32.dll")
var gdi32 = windows.NewLazySystemDLL("gdi32.dll")

func u16(s string) *uint16    { return windows.StringToUTF16Ptr(strings.ReplaceAll(s, "\x00", "")) }
func ptr[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }
func native(proc string, args ...uintptr) uintptr {
	r, _, _ := user32.NewProc(proc).Call(args...)
	return r
}

var readMemory = windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlMoveMemory")

// WM_DPICHANGED supplies an OS-owned RECT, valid only for this callback.
func dpiRect(address uintptr) (r win.RECT) {
	readMemory.Call(ptr(&r), address, unsafe.Sizeof(r))
	return
}

func dpi(hwnd win.HWND) float64 {
	v := win.GetDpiForWindow(hwnd)
	if v == 0 {
		return 1
	}
	return float64(v) / 96
}
func px(d float64, n int) int32 { return int32(d*float64(n) + .5) }
func workArea(hwnd win.HWND) win.RECT {
	var info win.MONITORINFO
	info.CbSize = uint32(unsafe.Sizeof(info))
	if win.GetMonitorInfo(win.MonitorFromWindow(hwnd, win.MONITOR_DEFAULTTOPRIMARY), &info) {
		return info.RcWork
	}
	return win.RECT{Right: win.GetSystemMetrics(0), Bottom: win.GetSystemMetrics(1)}
}
func createWindow(name string, style, ex uint32, parent win.HWND) win.HWND {
	class := windowClass
	if app != nil && app.root != 0 {
		class += ".Aux"
	}
	h := win.CreateWindowEx(ex, u16(class), u16(name), style, 0, 0, 1, 1, parent, 0, win.GetModuleHandle(nil), nil)
	if h == 0 {
		panic("CreateWindowEx failed: " + name)
	}
	return h
}

const appName = release.Product + " v" + release.Version

func windowTitle(label string) string {
	return release.Product + " " + label + " v" + release.Version
}

// Keep the singleton identifiers stable across upgrades.
const windowClass = "WTOverlay.Go.App.v2"
const (
	msgDispatch = win.WM_APP + 12
	msgTray     = win.WM_APP + 13
	msgShow     = win.WM_APP + 14
	timerKeys   = 5
	timerHUD    = 6
	timerToast  = 7
	timerInput  = 8
	timerUpdate = 9
)

type desktop struct {
	s           Settings
	path, local string
	root        win.HWND
	backend     *Backend
	engineReady chan struct{}
	panel       controlPanel
	artwork     wallpaperSet
	hud         chatHUD
	input       inputBox
	picker      regionPicker
	tray        win.NOTIFYICONDATA
	trayStyle   *trayMenuStyle
	toast       win.HWND
	toastVisual notificationMotion
	taskbar     uint32
	keys        [3]keyBinding
	captureKey  bool
	demo        bool
	exitCode    int
	terminating bool
	download    context.CancelFunc
	updates     updateState
	mu          sync.Mutex
	jobs        []func()
}

var app *desktop

func main() {
	runtime.LockOSThread()
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
	code := runApp(os.Args[1:])
	// runApp releases global hotkeys, model processes and the single-instance
	// mutex before we hand over to the new executable.
	if code == 0 && app != nil && app.updates.installing {
		app.updates.pending.install()
	}
	os.Exit(code)
}
func runApp(args []string) (result int) {
	path, local := settingsPaths()
	if slices.Contains(args, "--selftest") {
		return selfTest(args, baseSettings(), local)
	}
	if err := os.MkdirAll(local, 0700); err != nil {
		return failure(err)
	}
	logFile := filepath.Join(filepath.Dir(path), "Airlink.log")
	if st, e := os.Stat(logFile); e == nil && st.Size() > 4<<20 {
		os.Rename(logFile, logFile+".old")
	}
	if f, e := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); e == nil {
		defer f.Close()
		log.SetOutput(f)
	}
	defer func() {
		if v := recover(); v != nil {
			log.Print("Fatal: ", v)
			result = 1
		}
	}()
	s, err := loadSettings(path)
	if err != nil {
		return failure(err)
	}
	app = &desktop{s: s, path: path, local: local}
	tray := false
	for i, arg := range args {
		switch arg {
		case "--lang":
			if i+1 < len(args) {
				app.s.UI.Language = args[i+1]
			}
		case "--tray":
			tray = true
		default:
			if strings.HasPrefix(arg, "--demo-") {
				app.demo = true
			}
		}
	}
	if !app.demo {
		h, e := windows.CreateMutex(nil, false, u16("Local\\WTOverlay.Go.Desktop"))
		if e == windows.ERROR_ALREADY_EXISTS {
			if root := win.FindWindow(u16(windowClass), nil); root != 0 {
				win.PostMessage(root, msgShow, 0, 0)
			}
			if h != 0 {
				windows.CloseHandle(h)
			}
			return 0
		}
		if e != nil {
			return failure(e)
		}
		defer windows.CloseHandle(h)
	}
	app.loadWallpapers()
	win.CoInitializeEx(nil, 2)
	defer win.CoUninitialize()
	c := win.WNDCLASSEX{LpfnWndProc: syscall.NewCallback(wndProc), HInstance: win.GetModuleHandle(nil), LpszClassName: u16(windowClass),
		HCursor: win.LoadCursor(0, win.MAKEINTRESOURCE(32512)), HIcon: loadIcon(32), HIconSm: loadIcon(16)}
	c.CbSize = uint32(unsafe.Sizeof(c))
	if win.RegisterClassEx(&c) == 0 {
		return failure(fmt.Errorf("cannot initialize window class"))
	}
	c.LpszClassName = u16(windowClass + ".Aux")
	if win.RegisterClassEx(&c) == 0 {
		return failure(fmt.Errorf("cannot initialize auxiliary class"))
	}
	app.root = createWindow(appName, win.WS_OVERLAPPEDWINDOW|win.WS_CLIPCHILDREN, 0, 0)
	app.taskbar = win.RegisterWindowMessage(u16("TaskbarCreated"))
	app.backend = NewBackend(app.s, local)
	defer app.cleanup()
	if app.demo {
		if demoImmediate(app, args) {
			return app.exitCode
		}
	} else {
		app.addTray()
		app.bindKeys()
		app.startEngine(app.backend, nil)
		if !slices.Contains(args, "--skip-update") {
			app.scheduleUpdate(12 * time.Second)
		}
		app.acknowledgeUpdate(args)
		if !tray && s.Behavior.ShowStartupWindow && !s.Behavior.StartMinimized {
			app.openPanel("startup")
		}
	}
	var msg win.MSG
	for win.GetMessage(&msg, 0, 0, 0) > 0 {
		if app.input.edit != 0 && msg.HWnd == app.input.edit && app.input.key(app, &msg) {
			continue
		}
		win.TranslateMessage(&msg)
		win.DispatchMessage(&msg)
	}
	return app.exitCode
}
func failure(err error) int {
	log.Print(err)
	if len(os.Args) == 1 {
		win.MessageBox(0, u16(err.Error()), u16(appName), win.MB_ICONERROR)
	}
	return 1
}
func (a *desktop) cleanup() {
	a.mu.Lock()
	a.terminating = true
	a.jobs = nil
	a.mu.Unlock()
	a.stopUpdates()
	if a.download != nil {
		a.download()
	}
	if !a.demo {
		a.unbindKeys()
		win.Shell_NotifyIcon(win.NIM_DELETE, &a.tray)
	}
	if a.panel.testCancel != nil {
		a.panel.testCancel()
	}
	if a.panel.sender != nil {
		a.panel.sender.Release()
	}
	if a.panel.view != nil {
		a.panel.view.ShuttingDown()
	}
	a.hud.hide(a)
	a.hideNotice()
	a.input.close(a, false)
	if a.backend != nil {
		a.backend.Close()
	}
	if a.engineReady != nil {
		select {
		case <-a.engineReady:
		case <-time.After(4 * time.Second):
		}
	}
	win.DestroyWindow(a.root)
}
func (a *desktop) post(f func()) {
	a.mu.Lock()
	if a.terminating {
		a.mu.Unlock()
		return
	}
	signal := len(a.jobs) == 0
	a.jobs = append(a.jobs, f)
	a.mu.Unlock()
	if signal {
		win.PostMessage(a.root, msgDispatch, 0, 0)
	}
}
func (a *desktop) dispatch() {
	a.mu.Lock()
	jobs := a.jobs
	a.jobs = nil
	a.mu.Unlock()
	for _, job := range jobs {
		job()
	}
}
func (a *desktop) startEngine(b, previous *Backend) {
	ready := make(chan struct{})
	prior := a.engineReady
	a.engineReady = ready
	go func() {
		defer close(ready)
		if prior != nil {
			<-prior
		}
		if previous != nil {
			previous.Close()
		}
		a.post(func() {
			if a.backend != b {
				return
			}
			b.Start(func() {
				a.post(func() {
					if a.backend != b {
						return
					}
					a.panel.status(a)
					if a.hud.open && a.s.WarThunder.Enabled {
						a.hud.chat(a, false)
					}
				})
			})
		})
	}()
}
func loadIcon(size int32) win.HICON {
	return win.HICON(win.LoadImage(win.GetModuleHandle(nil), win.MAKEINTRESOURCE(1), 1, size, size, win.LR_SHARED))
}
func (a *desktop) addTray() {
	size := px(dpi(a.root), 16)
	n := win.NOTIFYICONDATA{HWnd: a.root, UID: 1, UFlags: win.NIF_MESSAGE | win.NIF_ICON | win.NIF_TIP, UCallbackMessage: msgTray, HIcon: loadIcon(size)}
	n.CbSize = uint32(unsafe.Sizeof(n))
	copy(n.SzTip[:], windows.StringToUTF16(appName))
	a.tray = n
	win.Shell_NotifyIcon(win.NIM_ADD, &a.tray)
}
func (a *desktop) menu() {
	if a.trayStyle != nil {
		return
	}
	t := a.s.tr
	labels := []string{t("启动页", "Home"), t("设置", "Settings"), t("黑话", "Slang"), t("设置识别区域", "Select region"), "", t("查看翻译", "Show translations"), t("输入翻译", "Translate a message"), "", t("退出", "Quit")}
	var pt win.POINT
	win.GetCursorPos(&pt)
	m, style := buildTrayMenu(labels, pt, a.root, a.s.UI.DarkMode && !highContrastEnabled())
	if m == 0 {
		return
	}
	a.trayStyle = style
	win.SetForegroundWindow(a.root)
	id := win.TrackPopupMenu(m, win.TPM_RETURNCMD|win.TPM_RIGHTBUTTON, pt.X, pt.Y, 0, a.root, nil)
	a.trayStyle = nil
	win.DestroyMenu(m)
	style.free()
	win.PostMessage(a.root, 0, 0, 0)
	switch id {
	case 1:
		a.openPanel("startup")
	case 2:
		a.openPanel("settings")
	case 3:
		a.openPanel("glossary")
	case 4:
		a.picker.start(a)
	case 6:
		a.toggleChat()
	case 7:
		a.input.show(a)
	case 9:
		win.PostQuitMessage(0)
	}
}
func wndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	a := app
	if hwnd == a.root && hwnd != 0 {
		if a.taskbar != 0 && msg == a.taskbar {
			a.addTray()
			return 0
		}
		switch msg {
		case win.WM_MEASUREITEM, win.WM_DRAWITEM:
			if wp == 0 && lp != 0 && a.trayStyle != nil && a.trayStyle.handle(msg, lp) {
				return 1
			}
		case msgDispatch:
			a.dispatch()
			return 0
		case msgShow:
			a.openPanel("startup")
			return 0
		case msgTray:
			if lp == win.WM_LBUTTONDBLCLK {
				a.openPanel("startup")
			} else if lp == win.WM_RBUTTONUP {
				a.menu()
			}
			return 0
		case win.WM_CLOSE:
			a.hidePanel()
			return 0
		case win.WM_SIZE:
			if a.panel.view != nil {
				a.panel.view.Resize()
			}
			return 0
		case win.WM_MOVE:
			if a.panel.view != nil {
				a.panel.view.NotifyParentWindowPositionChanged()
			}
		case win.WM_SETFOCUS:
			if a.panel.view != nil && win.IsWindowVisible(hwnd) {
				a.panel.view.Focus()
			}
		case win.WM_HOTKEY:
			a.trigger(int(wp))
			return 0
		case win.WM_TIMER:
			switch wp {
			case timerKeys:
				a.pollKeys()
			case timerHUD:
				a.hud.tick(a)
			case timerToast:
				a.tickNotice()
			case timerInput:
				a.input.tick(a)
			case timerUpdate:
				a.checkUpdate()
			}
			return 0
		case 0x02E0:
			r := dpiRect(lp)
			win.SetWindowPos(hwnd, 0, r.Left, r.Top, r.Right-r.Left, r.Bottom-r.Top, win.SWP_NOZORDER|win.SWP_NOACTIVATE)
			return 0
		case win.WM_ENDSESSION:
			if wp != 0 {
				a.updates.installing = false
				win.PostQuitMessage(0)
			}
		}
	} else if hwnd != 0 {
		if hwnd == a.input.window {
			return a.input.proc(a, hwnd, msg, wp, lp)
		}
		if hwnd == a.picker.window {
			return a.picker.proc(a, hwnd, msg, wp, lp)
		}
		if hwnd == a.hud.window || hwnd == a.toast {
			if msg == win.WM_MOUSEACTIVATE {
				return 3
			}
			if msg == win.WM_LBUTTONDOWN && hwnd == a.hud.window {
				a.hud.dismiss(a)
				return 0
			}
		}
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}
