package main

import (
	"errors"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Only an explicit opt-in can send. Old "simulateInput" settings never imply it.
func (s Settings) checkForward() error {
	if !s.Behavior.SendAfterCopy {
		return nil
	}
	game := s.Behavior.GameExecutable
	if filepath.Base(game) != game || len(game) <= 4 || !strings.EqualFold(filepath.Ext(game), ".exe") {
		return errors.New(s.tr("请填写游戏进程名，例如 aces.exe", "Enter a game executable name, e.g. aces.exe"))
	}
	k := s.Hotkeys
	v, m := k.ChatVK, k.ChatMods
	if v < 4 || v > 254 || m < 0 || m > 7 || v == win.VK_ESCAPE || v == win.VK_LWIN || v == win.VK_RWIN ||
		v == win.VK_SHIFT || v == win.VK_MENU || v == win.VK_CONTROL || (v >= 160 && v <= 165) ||
		(m&1 != 0 && (v == win.VK_F4 || v == win.VK_TAB || v == win.VK_RETURN)) ||
		(m&3 == 3 && v == win.VK_DELETE) || (v == 'V' && m == 2) {
		return errors.New(s.tr("请换一个游戏聊天键", "Choose a different game chat key"))
	}
	for _, combo := range [][2]int{{k.TranslateVK, k.TranslateMods}, {k.InputVK, k.InputMods}, {k.RegionVK, k.RegionMods}} {
		if combo == [2]int{v, m} || combo == [2]int{win.VK_RETURN, 0} || combo == [2]int{'V', 2} {
			return errors.New(s.tr("翻译器热键不能占用游戏聊天键、Enter 或 Ctrl + V", "App hotkeys must not use the game chat key, Enter or Ctrl + V"))
		}
	}
	return nil
}

func chatText(text string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	return strings.Join(strings.Fields(clean), " ")
}

// Isolate the Windows calls so the entire forwarding sequence can run against
// a simulated chat window in tests without touching a real game or clipboard.
type chatIO interface {
	copy(win.HWND, string) (uint32, bool)
	clipboardVersion() uint32
	focusGame(win.HWND, win.HWND, uint32, string) bool
	inGame(win.HWND, uint32) bool
	keysFree(int) bool
	press(int, int) bool
}
type windowsChat struct{}

func (windowsChat) clipboardVersion() uint32 { return uint32(native("GetClipboardSequenceNumber")) }
func (io windowsChat) copy(owner win.HWND, text string) (uint32, bool) {
	if !inputCopy(owner, text) {
		return 0, false
	}
	version := io.clipboardVersion()
	if win.HWND(native("GetClipboardOwner")) != owner {
		return 0, false
	}
	return version, true
}
func gameWindow(target win.HWND, pid uint32) bool {
	var current uint32
	return target != 0 && pid != 0 && win.IsWindowVisible(target) && win.GetWindowThreadProcessId(target, &current) != 0 && current == pid && !isOurWindow(target)
}
func (windowsChat) focusGame(editor, target win.HWND, pid uint32, game string) bool {
	if !gameWindow(target, pid) || win.GetForegroundWindow() != editor {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var name [4096]uint16
	n := uint32(len(name))
	if windows.QueryFullProcessImageName(handle, 0, &name[0], &n) != nil || !strings.EqualFold(filepath.Base(windows.UTF16ToString(name[:n])), game) {
		return false
	}
	if win.GetForegroundWindow() != editor {
		return false
	}
	win.ShowWindow(editor, win.SW_HIDE)
	if win.GetForegroundWindow() != target {
		win.SetForegroundWindow(target)
	}
	return true
}
func (windowsChat) inGame(target win.HWND, pid uint32) bool {
	return gameWindow(target, pid) && win.GetForegroundWindow() == target
}
func (windowsChat) keysFree(vk int) bool {
	return modifiers() == 0 && !keyHeld(win.VK_RETURN) && !keyHeld(win.VK_ESCAPE) && !keyHeld(vk) && !keyHeld('V')
}

// A chord is sent as one batch, with its modifiers released in reverse order.
func keyChord(vk, mods int) []win.KEYBD_INPUT {
	var held []int
	for _, m := range [][2]int{{2, win.VK_CONTROL}, {4, win.VK_SHIFT}, {1, win.VK_MENU}} {
		if mods&m[0] != 0 {
			held = append(held, m[1])
		}
	}
	held = append(held, vk)
	events := make([]win.KEYBD_INPUT, 0, len(held)*2)
	add := func(key int, up bool) {
		if key >= 4 && key <= 6 {
			mouse := win.MOUSE_INPUT{Type: win.INPUT_MOUSE}
			mouse.Mi.DwFlags = win.MOUSEEVENTF_MIDDLEDOWN
			if key != win.VK_MBUTTON {
				mouse.Mi.DwFlags = win.MOUSEEVENTF_XDOWN
				mouse.Mi.MouseData = uint32(key - 4)
			}
			if up {
				mouse.Mi.DwFlags <<= 1
			}
			events = append(events, *(*win.KEYBD_INPUT)(unsafe.Pointer(&mouse)))
			return
		}
		k := win.KEYBDINPUT{WVk: uint16(key), WScan: uint16(native("MapVirtualKeyW", uintptr(key), 0))}
		if up {
			k.DwFlags |= win.KEYEVENTF_KEYUP
		}
		if key >= win.VK_PRIOR && key <= win.VK_DOWN || key == win.VK_INSERT || key == win.VK_DELETE {
			k.DwFlags |= win.KEYEVENTF_EXTENDEDKEY
		}
		events = append(events, win.KEYBD_INPUT{Type: win.INPUT_KEYBOARD, Ki: k})
	}
	for _, key := range held {
		add(key, false)
	}
	for i := len(held) - 1; i >= 0; i-- {
		add(held[i], true)
	}
	return events
}
func (windowsChat) press(vk, mods int) bool {
	events := keyChord(vk, mods)
	return win.SendInput(uint32(len(events)), unsafe.Pointer(&events[0]), int32(unsafe.Sizeof(events[0]))) == uint32(len(events))
}

type forwardStep byte

const (
	restoreGame forwardStep = iota
	openChat
	pasteChat
	sendChat
)

type quickForward struct {
	step         forwardStep
	at, deadline time.Time
	version      uint32
}

// One timer tick per step. Never retry a sent chord: duplicate Enter can
// switch chat state or submit a second message.
func (q *quickForward) advance(io chatIO, now time.Time, w *inputBox, s Settings) (done, ok bool) {
	if now.After(q.deadline) || !s.Behavior.SendAfterCopy || q.version == 0 || io.clipboardVersion() != q.version {
		return true, false
	}
	if q.step != restoreGame && !io.inGame(w.target, w.pid) {
		return true, false
	}
	if now.Before(q.at) {
		return false, false
	}
	k := s.Hotkeys
	if !io.keysFree(k.ChatVK) {
		if q.step == restoreGame {
			return false, false
		}
		return true, false
	}
	switch q.step {
	case restoreGame:
		if s.checkForward() != nil || !io.focusGame(w.window, w.target, w.pid, s.Behavior.GameExecutable) {
			return true, false
		}
		q.step, q.at = openChat, now.Add(100*time.Millisecond)
	case openChat:
		if !io.press(k.ChatVK, k.ChatMods) {
			return true, false
		}
		q.step, q.at = pasteChat, now.Add(230*time.Millisecond)
	case pasteChat:
		if !io.press('V', 2) {
			return true, false
		}
		q.step, q.at = sendChat, now.Add(120*time.Millisecond)
	case sendChat:
		return true, io.press(win.VK_RETURN, 0)
	}
	return false, false
}
