package main

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/lxn/win"
	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
	"log"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

//go:embed web/index.html
var dashboard string

//go:embed app.ico
var iconData []byte

type controlPanel struct {
	view                    *edge.Chromium
	page                    string
	ready, loading, visible bool
	connected               bool
	testCancel              context.CancelFunc
	testID                  uint64
	sender                  *edge.ICoreWebView2
	demoFile                string
	demoSection             int
}
type request struct {
	Action       string
	TestID       uint64
	Page         string
	Settings     Settings
	APIKey       *string
	Wallpapers   map[string]string
	Show, Active bool
	Commit       bool
}
type packet = map[string]any

func (p *controlPanel) send(message packet) {
	if !p.ready || p.view == nil {
		return
	}
	b, err := json.Marshal(message)
	if err != nil {
		log.Print(err)
		return
	}
	// JSON is encoded, never interpolate field contents as executable script.
	p.view.Eval("window.wtReceive(" + string(b) + ")")
}
func (p *controlPanel) status(a *desktop) {
	if !p.visible || !p.ready {
		return
	}
	connected := a.backend.Snapshot().Connected
	if p.connected == connected {
		return
	}
	p.connected = connected
	p.send(packet{"type": "status", "ready": a.backend.Ready(), "connected": p.connected})
}

// The three views share one resizable host. Changing the frame, bounds or
// maximized state here on each route exposes the WebView backing surface.
func (a *desktop) sizePage(page string) {
	label := appName
	switch page {
	case "settings":
		label = windowTitle(a.s.tr("设置", "Settings"))
	case "glossary":
		label = windowTitle(a.s.tr("黑话", "Slang"))
	default:
		page = "startup"
	}
	first := a.panel.page == ""
	a.panel.page = page
	native("SetWindowTextW", uintptr(a.root), ptr(u16(label)))
	if !first {
		return
	}
	d := dpi(a.root)
	area := workArea(a.root)
	style := uint32(win.WS_OVERLAPPEDWINDOW | win.WS_CLIPCHILDREN)
	bounds := win.RECT{Right: px(d, 960), Bottom: px(d, 720)}
	native("AdjustWindowRectExForDpi", ptr(&bounds), uintptr(style), 0, 0, uintptr(win.GetDpiForWindow(a.root)))
	width := min(bounds.Right-bounds.Left, area.Right-area.Left)
	height := min(bounds.Bottom-bounds.Top, area.Bottom-area.Top)
	x, y := (area.Right+area.Left-width)/2, (area.Bottom+area.Top-height)/2
	if a.demo {
		// A host entirely outside the monitor can suspend the compositor
		// indefinitely. Keep its bounds on the monitor but make it invisible,
		// click-through, non-activating, and absent from the taskbar.
		const lwaAlpha = 2
		win.SetWindowLong(a.root, win.GWL_EXSTYLE, win.WS_EX_TOOLWINDOW|win.WS_EX_NOACTIVATE|win.WS_EX_LAYERED|win.WS_EX_TRANSPARENT)
		if native("SetLayeredWindowAttributes", uintptr(a.root), 0, 0, lwaAlpha) == 0 {
			x, y = -24000, -24000
		}
	}
	win.SetWindowPos(a.root, 0, x, y, width, height, win.SWP_NOZORDER|win.SWP_NOACTIVATE)
}
func (a *desktop) initializePage() {
	p := &a.panel
	s := a.s
	hasKey := s.API.APIKeyProtected != ""
	s.API.APIKeyProtected = ""
	if a.demo {
		s.UI.Animations = false
	}
	p.connected = a.backend.Snapshot().Connected || a.demo
	p.send(packet{"type": "init", "settings": s, "ready": a.backend.Ready(), "connected": p.connected, "hasKey": hasKey, "page": p.page,
		"preset": defaultGlossary(), "wallpapers": a.artwork.images, "icon": "data:image/x-icon;base64," + base64.StdEncoding.EncodeToString(iconData)})
	a.updateStatus()
}
func (a *desktop) openPanel(page string) {
	p := &a.panel
	if p.loading {
		return
	}
	wasVisible := p.visible
	a.sizePage(page)
	p.visible = true
	if p.view == nil {
		p.loading = true
		v := edge.NewChromium()
		v.DataPath = filepath.Join(a.local, "ui-cache")
		v.AdditionalBrowserArgs = []string{"--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-default-apps", "--no-first-run", "--disk-cache-size=8388608", "--disable-features=msEdgeTranslate,Translate,msEdgeShoppingAssistant"}
		v.SetErrorCallback(func(err error) { log.Print("WebView: ", err) })
		v.MessageCallback = func(message string, sender *edge.ICoreWebView2, args *edge.ICoreWebView2WebMessageReceivedEventArgs) {
			origin, err := args.GetSource()
			if err != nil || origin != "about:blank" {
				log.Print("rejected web origin ", origin)
				return
			}
			var req request
			if err := json.Unmarshal([]byte(message), &req); err != nil {
				// A bad numeric field can reject an otherwise valid JSON
				// message. Settle the UI without echoing any request data.
				log.Printf("Invalid UI request (%T)", err)
				if req.Action == "test" || req.Action == "save" {
					a.post(func() {
						p.send(packet{"type": "result", "action": req.Action, "testID": req.TestID,
							"error": a.s.tr("请检查输入的数字格式和范围。", "Check the number formats and ranges.")})
					})
				}
				return
			}
			if a.demo && p.sender == nil {
				sender.AddRef()
				p.sender = sender
			}
			a.post(func() { a.handle(req) })
		}
		if !v.Embed(uintptr(a.root)) {
			p.loading = false
			p.visible = false
			if a.demo {
				a.exitCode = 1
				win.PostQuitMessage(1)
			} else {
				win.MessageBox(0, u16(a.s.tr("无法启动设置界面，请检查 Microsoft Edge WebView2 运行时。", "Check the Microsoft Edge WebView2 runtime.")), u16(appName), win.MB_ICONERROR)
			}
			return
		}
		p.view = v
		if options, e := v.GetSettings(); e == nil {
			options.PutAreDevToolsEnabled(false)
			options.PutAreDefaultContextMenusEnabled(false)
			options.PutIsZoomControlEnabled(false)
			options.PutAreHostObjectsAllowed(false)
		}
		a.panelTheme(a.s.UI.DarkMode)
		v.Resize()
		v.Show()
		html := dashboard
		if a.s.UI.DarkMode {
			html = strings.Replace(html, "<html ", `<html class="dark" `, 1)
		}
		v.NavigateToString(html)
	} else {
		if wasVisible {
			p.send(packet{"type": "page", "page": page})
		} else {
			a.panelTheme(a.s.UI.DarkMode)
			p.view.Show()
			p.view.Resize()
			a.initializePage()
		}
	}
	if p.ready || a.demo {
		a.showPanel()
	}
}

var setDwmAttribute = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")

// Keep the frame and the surface behind the WebView in sync without
// recreating the native window. Unsupported DWM attributes are optional.
func (a *desktop) panelTheme(dark bool) {
	if view := a.panel.view; view != nil {
		if dark {
			view.SetBackgroundColour(17, 24, 32, 255)
		} else {
			view.SetBackgroundColour(242, 245, 248, 255)
		}
	}
	if a.root == 0 || setDwmAttribute.Find() != nil || highContrastEnabled() {
		return
	}
	set := func(attr uintptr, value uint32) {
		setDwmAttribute.Call(uintptr(a.root), attr, ptr(&value), 4)
	}
	if dark {
		set(20, 1)        // DWMWA_USE_IMMERSIVE_DARK_MODE
		set(35, 0x201811) // DWMWA_CAPTION_COLOR (COLORREF)
		set(36, 0xfaf3ed) // DWMWA_TEXT_COLOR
	} else {
		set(20, 0)
		set(35, 0xffffffff)
		set(36, 0xffffffff)
	}
}

func (a *desktop) showPanel() {
	if !a.panel.visible {
		return
	}
	if a.demo {
		win.ShowWindow(a.root, win.SW_SHOWNOACTIVATE)
		a.panel.view.Show()
	} else {
		if win.IsIconic(a.root) {
			win.ShowWindow(a.root, win.SW_RESTORE)
		} else {
			win.ShowWindow(a.root, win.SW_SHOW)
		}
		win.SetForegroundWindow(a.root)
		a.panel.view.Focus()
	}
}
func (a *desktop) hidePanel() {
	// Hide the host first so WebView focus changes cannot reactivate it.
	a.panel.visible = false
	win.ShowWindow(a.root, win.SW_HIDE)
	a.setCaptureKey(false)
	a.panel.cancelTest()
	if a.panel.view != nil {
		a.panel.view.Hide()
	}
}
func (p *controlPanel) result(action string, err error) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	result := packet{"type": "result", "action": action, "error": message}
	if action == "test" {
		result["testID"] = p.testID
	}
	var limit *rateLimitError
	if errors.As(err, &limit) {
		result["retryAt"] = limit.until.UnixMilli()
	}
	p.send(result)
}

func (p *controlPanel) cancelTest() {
	if p.testCancel != nil {
		p.testCancel()
		p.testCancel = nil
	}
}

func (a *desktop) setCaptureKey(active bool) {
	if a.captureKey == active || a.demo {
		return
	}
	a.captureKey = active
	if active {
		a.unbindKeys()
	} else {
		a.bindKeys()
	}
}
func (a *desktop) handle(req request) {
	p := &a.panel
	switch req.Action {
	case "ready":
		p.ready = true
		p.loading = false
		a.initializePage()
		a.showPanel()
		if a.demo {
			a.captureDashboard()
		}
	case "hide":
		a.hidePanel()
	case "checkUpdate":
		a.checkUpdate()
	case "feedback", "profile":
		// The web UI cannot supply a URL, credentials or message contents.
		if !a.demo && !win.ShellExecute(a.root, u16("open"), u16(supportLink(req.Action)), nil, nil, win.SW_SHOWNORMAL) {
			p.result(req.Action, errors.New(a.s.tr("浏览器未打开，可在 B 站搜索 UID 497707018", "Browser unavailable. Search Bilibili for UID 497707018.")))
		}
	case "page":
		if req.Page != p.page {
			a.sizePage(req.Page)
		}
	case "capture":
		a.setCaptureKey(req.Active)
	case "theme":
		// Settings changes are previews. The home shortcut persists only
		// the appearance preference, without touching the engine or HUD.
		if req.Commit {
			next := a.s
			next.UI.DarkMode = req.Active
			if err := saveSettings(a.path, next); err != nil {
				a.panelTheme(a.s.UI.DarkMode)
				p.result("theme", err)
				return
			}
			a.s = next
			p.result("theme", nil)
		}
		a.panelTheme(req.Active)
	case "pick":
		a.picker.start(a)
	case "startup":
		next := a.s
		next.Behavior.ShowStartupWindow = req.Show
		if err := saveSettings(a.path, next); err != nil {
			a.notice(err.Error(), true)
		} else {
			a.s = next
		}
	case "cancelTest":
		if req.TestID == p.testID {
			p.cancelTest()
		}
	case "save", "test":
		p.cancelTest()
		p.testID = req.TestID
		s := req.Settings
		s.normalize()
		if req.Action == "save" {
			if err := s.checkForward(); err != nil {
				p.result(req.Action, err)
				return
			}
		}
		if !s.Local.Enabled {
			if _, err := s.cloudURL(); err != nil {
				p.result(req.Action, err)
				return
			}
		}
		s.API.APIKeyProtected = a.s.API.APIKeyProtected
		if req.APIKey != nil {
			cipher, err := encodeAPIKey(*req.APIKey)
			if err != nil {
				p.result(req.Action, err)
				return
			}
			s.API.APIKeyProtected = cipher
		} else if s.API.BaseURL != a.s.API.BaseURL && s.API.APIKeyProtected != "" {
			p.result(req.Action, errors.New(s.tr("更改 API 地址后，请重新输入密钥。", "Re-enter the key after changing the API endpoint.")))
			return
		}
		if req.Action == "test" {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			p.testCancel = cancel
			go func() {
				defer cancel()
				test := NewBackend(s, a.local)
				defer test.Close()
				err := test.Test(ctx)
				if errors.Is(err, context.DeadlineExceeded) {
					err = errors.New(s.tr("连接测试超时，请检查网络或代理后重试。", "Connection test timed out. Check the network or proxy and retry."))
				}
				a.post(func() {
					if p.testCancel != nil && req.TestID == p.testID {
						p.testCancel = nil
						p.result("test", err)
					}
				})
			}()
			return
		}
		if err := a.saveWithWallpapers(&s, req.Wallpapers); err != nil {
			p.result("save", err)
			return
		}
		prev := a.s
		a.s = s
		if prev.UI.AutoUpdate != s.UI.AutoUpdate {
			a.stopUpdates()
			a.scheduleUpdate(time.Second)
			a.updateStatus()
		}
		if prev.UI.DarkMode != s.UI.DarkMode {
			a.panelTheme(s.UI.DarkMode)
		}
		a.setCaptureKey(false)
		if prev.Behavior.SendAfterCopy != s.Behavior.SendAfterCopy || prev.Behavior.GameExecutable != s.Behavior.GameExecutable ||
			prev.Hotkeys.ChatVK != s.Hotkeys.ChatVK || prev.Hotkeys.ChatMods != s.Hotkeys.ChatMods {
			a.input.close(a, false)
		}
		if prev.Hotkeys != s.Hotkeys {
			a.unbindKeys()
			a.bindKeys()
		}
		a.hud.hide(a)
		timingChanged := prev.WarThunder.Pretranslate != s.WarThunder.Pretranslate
		prev.WarThunder.Pretranslate = s.WarThunder.Pretranslate
		if prev.Local != s.Local || prev.API != s.API || prev.WarThunder != s.WarThunder || prev.UI.Language != s.UI.Language || !reflect.DeepEqual(prev.Prompt, s.Prompt) {
			a.input.close(a, false)
			old := a.backend
			a.backend = NewBackend(s, a.local)
			a.startEngine(a.backend, old)
			p.status(a)
		} else if timingChanged {
			a.backend.SetPretranslate(s.WarThunder.Pretranslate)
		}
		// Reflect normalized native defaults in the UI. Never send a key or its
		// protected representation back to the web content.
		hasKey := s.API.APIKeyProtected != ""
		s.API.APIKeyProtected = ""
		p.send(packet{"type": "result", "action": "save", "settings": s, "hasKey": hasKey})
	case "download":
		if a.download != nil {
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		a.download = cancel
		go func(b *Backend) {
			defer cancel()
			var last time.Time
			err := b.Download(ctx, func(name string, done, total int64) {
				if time.Since(last) < 80*time.Millisecond && done != total {
					return
				}
				last = time.Now()
				a.post(func() { p.send(packet{"type": "progress", "name": name, "done": done, "total": total}) })
			})
			a.post(func() {
				a.download = nil
				p.result("download", err)
				p.send(packet{"type": "status", "ready": a.backend.Ready(), "connected": a.backend.Snapshot().Connected})
			})
		}(a.backend)
	case "cancelDownload":
		if a.download != nil {
			a.download()
		}
	default:
		log.Print(fmt.Sprintf("Unknown UI operation %.30s", req.Action))
	}
}
