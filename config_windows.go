package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unsafe"
)

func profileOverride() string {
	// Some older launchers set the second name to isolate their settings.
	for _, name := range []string{"AIRLINK_DATA", "GAMETRANS_DATA"} {
		if root := os.Getenv(name); root != "" {
			return root
		}
	}
	return ""
}

func settingsPaths() (string, string) {
	executable, _ := os.Executable()
	return resolveProfile(filepath.Dir(executable), profileOverride())
}

func resolveProfile(folder, override string) (settings, assets string) {
	if override != "" {
		return filepath.Join(override, "settings.json"), filepath.Join(override, "local")
	}
	assets = filepath.Join(folder, "local")
	if _, err := os.Stat(filepath.Join(folder, "portable.txt")); err != nil {
		folder = assets
	}
	return filepath.Join(folder, "settings.json"), assets
}

func defaultHotkeys() HotkeyOptions {
	return HotkeyOptions{TranslateVK: win.VK_F5, InputVK: win.VK_F8, ChatVK: win.VK_RETURN}
}

func baseSettings() Settings {
	return Settings{
		UI:         UIOptions{Language: "zh", Animations: true, AutoUpdate: true, AccentColor: "#D9353A", BgColor: "#F2F5F8", WallpaperOpacity: .8},
		API:        APIOptions{BaseURL: defaultCloudURL, Model: "deepseek-flash", Detail: "high", MaxTokens: 2048, Temperature: 0.2, TimeoutSeconds: 90},
		Local:      LocalOptions{Enabled: true, Port: 19911, ContextSize: 2048},
		WarThunder: WarThunderOptions{true, "http://127.0.0.1:8111", true, true, true, 6},
		Prompt:     PromptOptions{GameName: "战争雷霆", SourceLanguage: "auto", TargetLanguage: "zh", InputSourceLanguage: "zh", InputTargetLanguage: "en", OutputMode: "translated"},
		Overlay:    OverlayOptions{WallpaperOpacity: .38, InputWallpaper: true, AutoHideSeconds: 6, BgColor: "#18181B", BgOpacity: .78, TextColor: "#FFFFFF", FontFamily: "PingFang SC", FontSize: 20, Padding: 10, CornerRadius: 10, BorderColor: "#FFFFFF", TextAlign: "left", ShowStatus: true, AutoScaleFont: true, OverflowMode: "expand", MinFontSize: 13, VerticalAlign: "center", ClickThrough: true, ExcludeFromCapture: true},
		Hotkeys:    defaultHotkeys(),
		Behavior:   BehaviorOptions{ShowStartupWindow: true, InputOpacity: .78, ShowLatency: true, GameExecutable: "aces.exe"},
	}
}
func loadSettings(path string) (Settings, error) {
	s := baseSettings()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		s.Prompt.Glossary = defaultGlossary()
		return s, nil
	}
	if err != nil {
		return s, err
	}
	// Profiles predating quick send used YaHei as the default. Respect any
	// explicit font selection in newer profiles, including a return to YaHei.
	s.Hotkeys.ChatVK = 0
	if err = json.Unmarshal(bytes.TrimPrefix(b, []byte{239, 187, 191}), &s); err != nil {
		return s, fmt.Errorf("settings.json: %w", err)
	}
	if s.Hotkeys.ChatVK == 0 && s.Overlay.FontFamily == "Microsoft YaHei UI" {
		s.Overlay.FontFamily = "PingFang SC"
	}
	s.normalize()
	return s, nil
}
func (r Region) valid() bool { return r.HasRegion && r.Right-r.Left >= 8 && r.Bottom-r.Top >= 8 }
func (s *Settings) normalize() {
	s.limitControls()
	s.UI.AccentColor = normalizeColor(s.UI.AccentColor, "#D9353A")
	s.UI.BgColor = normalizeColor(s.UI.BgColor, "#F2F5F8")
	s.Overlay.BgColor = normalizeColor(s.Overlay.BgColor, "#18181B")
	s.Overlay.TextColor = normalizeColor(s.Overlay.TextColor, "#FFFFFF")
	s.Overlay.BorderColor = normalizeColor(s.Overlay.BorderColor, "#FFFFFF")
	if s.UI.Language != "en" {
		s.UI.Language = "zh"
	}
	s.WarThunder.BaseURL = strings.TrimRight(strings.TrimSpace(s.WarThunder.BaseURL), "/")
	if u, e := url.Parse(s.WarThunder.BaseURL); e != nil || u.Scheme != "http" || u.User != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" && u.Hostname() != "::1") {
		s.WarThunder.BaseURL = "http://127.0.0.1:8111"
	}
	s.API.BaseURL = strings.TrimSpace(s.API.BaseURL)
	s.API.Model = strings.TrimSpace(s.API.Model)
	s.API.Detail = strings.TrimSpace(s.API.Detail)
	if s.API.BaseURL == "" {
		s.API.BaseURL = defaultCloudURL
	}
	if s.API.Model == "" {
		s.API.Model = "deepseek-flash"
	}
	if s.Prompt.SourceLanguage == "" {
		s.Prompt.SourceLanguage = "auto"
	}
	if s.Prompt.TargetLanguage == "" {
		s.Prompt.TargetLanguage = "zh"
	}
	if s.Prompt.InputSourceLanguage == "" {
		s.Prompt.InputSourceLanguage = "zh"
	}
	if s.Prompt.InputTargetLanguage == "" {
		s.Prompt.InputTargetLanguage = "en"
	}
	if s.Prompt.OutputMode != "bilingual" && s.Prompt.OutputMode != "ocr" {
		s.Prompt.OutputMode = "translated"
	}
	clean := make([]GlossaryEntry, 0, len(s.Prompt.Glossary))
	for _, g := range s.Prompt.Glossary {
		if t := strings.TrimSpace(g.Term); t != "" {
			clean = append(clean, GlossaryEntry{t, strings.TrimSpace(g.Meaning)})
		}
	}
	s.Prompt.Glossary = clean
	defaultKeys := defaultHotkeys()
	if s.Hotkeys.TranslateVK == 0 {
		s.Hotkeys.TranslateVK = defaultKeys.TranslateVK
	}
	if s.Hotkeys.InputVK == 0 {
		s.Hotkeys.InputVK = defaultKeys.InputVK
	}
	if s.Hotkeys.ChatVK == 0 {
		s.Hotkeys.ChatVK, s.Hotkeys.ChatMods = defaultKeys.ChatVK, 0
	}
	s.Behavior.GameExecutable = strings.TrimSpace(s.Behavior.GameExecutable)
	if s.Behavior.GameExecutable == "" {
		s.Behavior.GameExecutable = "aces.exe"
	}
	r := &s.Region
	if r.Left > r.Right {
		r.Left, r.Right = r.Right, r.Left
	}
	if r.Top > r.Bottom {
		r.Top, r.Bottom = r.Bottom, r.Top
	}
	r.HasRegion = r.valid()
}
func saveSettings(path string, s Settings) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, ".settings-*.tmp", b)
}

// Stage in the destination directory so the final rename stays on one volume.
func writeFileAtomic(path, pattern string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Use the current user's DPAPI identity, compatible with the previous executable.
func dpapi(data []byte, protect bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, nil
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var result windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&in, windows.StringToUTF16Ptr(appName), nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &result)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &result)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(result.Data)))
	return bytes.Clone(unsafe.Slice(result.Data, result.Size)), nil
}
func decodeAPIKey(protected string) string {
	data, e := base64.StdEncoding.DecodeString(protected)
	if e != nil {
		return ""
	}
	plain, _ := dpapi(data, false)
	return string(plain)
}
func encodeAPIKey(key string) (string, error) {
	data, e := dpapi([]byte(strings.TrimSpace(key)), true)
	return base64.StdEncoding.EncodeToString(data), e
}
func (s Settings) tr(zh, en string) string {
	if s.UI.Language == "en" {
		return en
	}
	return zh
}
