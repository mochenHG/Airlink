package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/lxn/win"
	"image"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// The command never loads the player's key or launches a model or UI. Fixtures
// are synthetic, all HTTP is handled in memory, and writes stay under outDir.
func selfTest(args []string, s Settings, localDir string) int {
	outDir := "selftest_out"
	if i := slices.Index(args, "--selftest"); i >= 0 && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
		outDir = args[i+1]
	}
	if err := os.MkdirAll(outDir, 0700); err != nil {
		return 1
	}
	temp, err := os.MkdirTemp(outDir, ".selftest-*")
	if err != nil {
		return 1
	}
	defer os.Remove(temp)
	var report strings.Builder
	fmt.Fprintln(&report, appName+" / Go ·", s.tr("离线自检", "Offline self-test"))
	passed, failed := 0, 0
	check := func(name string, run func() error) {
		if err := run(); err != nil {
			failed++
			fmt.Fprintf(&report, "[FAIL] %s — %v\n", name, err)
		} else {
			passed++
			fmt.Fprintln(&report, "[PASS]", name)
		}
	}

	check(s.tr("配置读写、快捷键与范围归一化", "Settings, hotkeys and bounds"), func() error {
		path := filepath.Join(temp, "settings.json")
		defer os.Remove(path)
		cfg, err := loadSettings(path)
		if err != nil {
			return err
		}
		if cfg.UI.DarkMode || !cfg.UI.Animations || cfg.Hotkeys.TranslateVK != win.VK_F5 || cfg.Hotkeys.InputVK != win.VK_F8 ||
			cfg.Hotkeys.TranslateMods != 0 || cfg.Hotkeys.InputMods != 0 ||
			cfg.Overlay.AutoHideSeconds != 6 || !cfg.WarThunder.Enabled || !cfg.WarThunder.Pretranslate || cfg.WarThunder.RecentCount != 6 ||
			cfg.Local.Port != 19911 || len(cfg.Prompt.Glossary) <= 60 {
			return errors.New("unexpected defaults or missing glossary")
		}
		cfg.UI.Animations = false
		cfg.UI.DarkMode = true
		cfg.Hotkeys.TranslateVK, cfg.Hotkeys.InputVK = 0, 0
		cfg.WarThunder.Pretranslate = false
		cfg.WarThunder.BaseURL = "invalid"
		cfg.WarThunder.RecentCount = 0
		cfg.Overlay.AutoHideSeconds = 90
		cfg.Region = Region{HasRegion: true, Left: 123, Top: 101, Right: -12, Bottom: 35}
		if err := saveSettings(path, cfg); err != nil {
			return err
		}
		got, err := loadSettings(path)
		if err != nil {
			return err
		}
		if !got.UI.DarkMode || got.Hotkeys.TranslateVK != win.VK_F5 || got.Hotkeys.InputVK != win.VK_F8 ||
			got.UI.Animations || got.WarThunder.Pretranslate || got.WarThunder.BaseURL != "http://127.0.0.1:8111" ||
			got.WarThunder.RecentCount != 1 || got.Overlay.AutoHideSeconds != 60 ||
			!got.Region.valid() || got.Region.Left != -12 || got.Region.Bottom != 101 ||
			!slices.Equal(cfg.Prompt.Glossary, got.Prompt.Glossary) {
			return errors.New("settings did not round-trip or normalize")
		}
		got.Overlay.AutoHideSeconds = -1
		got.normalize()
		if got.Overlay.AutoHideSeconds != 0 {
			return errors.New("invalid lower limit for auto-hide")
		}
		return nil
	})
	check(s.tr("个性化、快捷转发与私信入口", "Appearance, quick send and feedback"), func() error {
		cfg := baseSettings()
		if cfg.Behavior.SendAfterCopy || cfg.Hotkeys.ChatVK != 13 || cfg.UI.Wallpaper != "" || cfg.Overlay.Wallpaper != "" {
			return errors.New("unexpected defaults")
		}
		cfg.UI.AccentColor = "invalid"
		cfg.UI.WallpaperOpacity = -1
		cfg.Overlay.WallpaperOpacity = 2
		cfg.WarThunder.RecentCount = 350
		cfg.normalize()
		if cfg.UI.AccentColor != "#D9353A" || cfg.UI.WallpaperOpacity != 0 || cfg.Overlay.WallpaperOpacity != 1 || cfg.WarThunder.RecentCount != 350 {
			return errors.New("appearance or history settings")
		}
		if !strings.Contains(dashboard, "<title>"+appName+"</title>") || !strings.HasSuffix(supportLink("feedback"), supportUID) || supportLink("other") != "" {
			return errors.New("branding or feedback link")
		}
		return nil
	})
	check("Windows DPAPI", func() error {
		const fixture = appName + " 示例测试 123"
		encoded, err := encodeAPIKey(fixture)
		if err != nil {
			return err
		}
		if encoded == "" || encoded == fixture || decodeAPIKey(encoded) != fixture || decodeAPIKey("invalid!") != "" {
			return errors.New("DPAPI round-trip failed")
		}
		return nil
	})
	check(s.tr("黑话匹配与混元提示词", "Slang matching and Hy-MT2 prompt"), checkLocalPrompt)
	check(s.tr("缩写、提示词复述与云端翻译方向", "Chat shortcuts, echo detection and cloud languages"), checkChatTranslation)
	check(s.tr("8111 宽松解析、频道与无线电", "8111 JSON, channels and radio"), checkChatParsing)
	check(s.tr("8111 轮询、缓存、翻译优先级与换局", "8111 polling, cache, priority and resets"),
		func() error { return checkChatSession(temp) })
	check(s.tr("OCR 内嵌运行库、行定位、解码与取消", "OCR runtime, line extraction, decoding and cancellation"), checkOCRPipeline)
	fmt.Fprintf(&report, "\n%d passed, %d failed\n", passed, failed)
	if err := os.WriteFile(filepath.Join(outDir, "report.txt"), []byte(report.String()), 0600); err != nil || failed != 0 {
		return 1
	}
	return 0
}

func checkLocalPrompt() error {
	cfg := baseSettings().Prompt
	for index := range 210 {
		cfg.Glossary = append(cfg.Glossary, GlossaryEntry{fmt.Sprintf("x%d", index), "unused"})
	}
	cfg.Glossary = append(cfg.Glossary, GlossaryEntry{"AA", "防空车"}, GlossaryEntry{"SPAA", "自行高炮"},
		GlossaryEntry{"верт", "直升机"}, GlossaryEntry{"支援", "support"})
	prompt := localPrompt("spaa, ВЕРТушка", "zh", cfg)
	if !strings.HasPrefix(prompt, "<\uFF5Chy_begin\u2581of\u2581sentence\uFF5C><\uFF5Chy_User\uFF5C>") ||
		!strings.HasSuffix(prompt, "spaa, ВЕРТушка<\uFF5Chy_EOT\uFF5C>") ||
		!strings.Contains(prompt, "SPAA 翻译成 自行高炮") || !strings.Contains(prompt, "верт 翻译成 直升机") ||
		strings.Contains(prompt, "防空车") || strings.Contains(prompt, "unused") ||
		!strings.Contains(localPrompt("请支援我们", "en", cfg), "支援 翻译成 support") ||
		strings.Contains(localPrompt("hello", "zh", cfg), "参考下面的翻译") {
		return errors.New("wrong glossary entries or chat template")
	}
	return nil
}

func checkChatTranslation() error {
	s := baseSettings()
	s.Prompt.Glossary = defaultGlossary()
	s.Local.Enabled = false
	if got, ok := shortChat("HF!", s.Prompt); !ok || got != "玩得开心！" || !badLocalOutput("hf", "《战争雷霆》玩家聊天，用自然口语，保留否定、语气、数字和坐标。") {
		return errors.New("invalid shorthand or prompt-echo filter")
	}
	inbound := cloudTextMessages(s, "hf", false)
	outbound := cloudTextMessages(s, "等我", true)
	if s.f8Model() != s.API.Model || inbound[1]["content"] != "hf" || !strings.Contains(inbound[0]["content"].(string), "hf = 玩得开心") ||
		!strings.Contains(inbound[0]["content"].(string), "目标语言：中文") || !strings.Contains(outbound[0]["content"].(string), "目标语言：英语") {
		return errors.New("incorrect engine or translation direction")
	}
	return nil
}

func checkChatParsing() error {
	data := "[{\"id\":7,\"mode\":\"己\u200b方队友\",\"sender\":\"A\",\"time\":1.25," +
		"\"msg\":\"<color=#abc123>Hello <color=#000000>world</color></color>\t /t \\\\tthere\u0001\n again\",},]" +
		"{\"messages\":[{\"id\":8,\"mode\":\"公屏全体\",\"enemy\":true,\"msg\":\"Hi\"}]}"
	rows, err := parseGameChat([]byte(data))
	if err != nil {
		return err
	}
	if len(rows) != 2 || *rows[0].ID != 7 || rows[0].Sender != "A" || rows[0].Mode != "Team" ||
		rows[0].Time != 1.25 || rows[0].Msg != "Hello world there again" || !rows[1].Enemy || rows[1].Mode != "All" {
		return errors.New("invalid chat fields or control cleanup")
	}
	for _, text := range []string{"Cover me!", "Defend the A point.", "Атакуйте точку D!", "需要支援！", "小\u200b黑子露出鸡脚了！看标点！ [E5]"} {
		if !isRadio(text) {
			return fmt.Errorf("unrecognized radio phrase %q", text)
		}
	}
	if isRadio("Cover me behind the bridge") || isRadio("我觉得进攻 A 点不好") || isChineseMessage("私は日本語です") {
		return errors.New("misclassified player text")
	}
	return nil
}

type selfTestTransport struct {
	mu           sync.Mutex
	ids, prompts []string
}

func (mock *selfTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if req.Body != nil {
		defer req.Body.Close()
	}
	status := http.StatusOK
	var body string
	switch req.Method + " " + req.URL.Path {
	case "GET /gamechat":
		mock.ids = append(mock.ids, req.URL.Query().Get("lastId"))
		switch len(mock.ids) {
		case 1:
			body = "[{\"id\":10,\"sender\":\"NameOnly\",\"msg\":\"Hello\"},{\"id\":11,\"msg\":\"你好\"},{\"id\":12,\"msg\":\"Cover me!\"}]"
		case 2:
			body = "[{\"id\":12,\"msg\":\"Cover me!\"},{\"id\":13,\"msg\":\"第二条\"}]"
		case 3:
			body = "[{\"id\":1,\"msg\":\"Another match\"}]"
		case 4, 5:
			status = http.StatusServiceUnavailable
		default:
			body = "[]"
		}
	case "GET /health":
		body = "{\"status\":\"ok\"}"
	case "POST /completion":
		var payload struct{ Prompt string }
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			return nil, err
		}
		mock.prompts = append(mock.prompts, payload.Prompt)
		body = "{\"content\":\"  译文  \"}"
	default:
		return nil, errors.New("unexpected request")
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func checkChatSession(dir string) error {
	cfg := baseSettings()
	cfg.WarThunder.FilterRadio = false
	cfg.WarThunder.Pretranslate = false
	cfg.Prompt.OutputMode = "bilingual"
	backend := NewBackend(cfg, dir)
	defer backend.Close()
	mock := new(selfTestTransport)
	backend.localHTTP.Transport = mock
	changed := make(chan struct{}, 1)
	backend.Start(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for i, want := range []int{3, 4, 1, 1, 0, 0} {
		backend.Refresh()
		for {
			select {
			case <-deadline.C:
				return fmt.Errorf("poll %d timed out", i+1)
			case <-changed:
			}
			state := backend.Snapshot()
			if state.Pending || len(state.Lines) != want || state.Connected != (i != 3 && i != 4) {
				continue
			}
			if i == 0 && (state.Lines[0].Original != "Hello" || state.Lines[0].Text != "译文" ||
				state.Lines[0].Sender != "NameOnly" || state.Lines[1].Text != "你好" || !state.Lines[2].Radio) {
				return errors.New("unexpected bilingual chat, sender or radio flag")
			}
			if i == 2 && state.Lines[0].ID != 1 {
				return errors.New("old chat leaked across rounds")
			}
			break
		}
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if !slices.Equal(mock.ids, []string{"0", "12", "13", "1", "1", "0"}) || len(mock.prompts) != 3 {
		return errors.New("wrong polling cursor or duplicate inference")
	}
	for i, source := range []string{"Hello", "Cover me!", "Another match"} {
		if strings.Contains(mock.prompts[i], "NameOnly") || !strings.HasSuffix(mock.prompts[i], source+"<\uFF5Chy_EOT\uFF5C>") {
			return errors.New("incorrect translation order or sender in prompt")
		}
	}
	return nil
}

func checkOCRPipeline() error {
	for _, name := range []string{"onnxruntime.dll", "onnxruntime_providers_shared.dll"} {
		file, err := ocrRuntimeFiles.Open("resources/ocr/" + name)
		if err != nil {
			return err
		}
		var header [2]byte
		_, err = io.ReadFull(file, header[:])
		file.Close()
		if err != nil || string(header[:]) != "MZ" {
			return fmt.Errorf("invalid %s", name)
		}
	}
	pixels := make([]float32, 64*48)
	for _, top := range []int{4, 28} {
		for y := top; y < top+6; y++ {
			for x := 6; x < 56; x++ {
				pixels[y*64+x] = .97
			}
		}
	}
	boxes := ocrBoxes(pixels, 64, 48, image.Rect(0, 0, 320, 240))
	if len(boxes) != 2 || boxes[0].Max.Y >= boxes[1].Min.Y {
		return errors.New("line localization failed")
	}
	scores := []float32{0, 1, 0, 0, 1, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1}
	if decodeOCR(scores, []string{"", "a", "b"}) != "aab" {
		return errors.New("CTC decoding failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ocrLines(ctx, image.NewRGBA(image.Rect(0, 0, 10, 10)), "auto", ""); !errors.Is(err, context.Canceled) {
		return errors.New("OCR cancellation failed")
	}
	return nil
}
