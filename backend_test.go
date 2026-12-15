package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackendModelIntegration(t *testing.T) {
	dir := os.Getenv("WT_TEST_MODEL_DIR")
	if dir == "" {
		t.Skip("set WT_TEST_MODEL_DIR to a disposable local resource directory")
	}
	cfg := baseSettings()
	cfg.Prompt.Glossary = defaultGlossary()
	// Reserve a fresh loopback port, never the installed application's port.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Local.Port = listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	if cfg.Local.Port == 19911 {
		t.Fatal("unexpected reserved port")
	}
	cfg.Local.Threads = 4
	b := NewBackend(cfg, dir)
	defer b.Close()
	if !b.Ready() {
		t.Fatal("missing test assets")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for _, test := range []struct {
		input bool
		text  string
	}{
		{false, "Wait for me at D4!"}, {false, "Спасибо за помощь!"}, {true, "别占点，等我一起。"},
	} {
		result, err := b.Translate(ctx, test.text, test.input)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("port %d %s -> %s", cfg.Local.Port, test.text, result)
		if result == "" || (!test.input && !containsHan(result)) || (test.input && containsHan(result)) {
			t.Fatalf("wrong output language: %s", result)
		}
	}
	if b.child == nil {

		t.Fatal("expected isolated owned server")
	}
	// Exercise polling through translation with a real model but no game data.
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/gamechat" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("lastId") != "0" {
			fmt.Fprint(w, "[]")
			return
		}
		fmt.Fprint(w, `[{"id":7,"mode":"Team","sender":"Player_872","msg":"Thank you for helping me!"}]`)
	}))
	defer mock.Close()
	b.settings.WarThunder.BaseURL = mock.URL
	changed := make(chan struct{}, 8)
	b.Start(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	for {
		select {
		case <-ctx.Done():
			t.Fatal("model chat timeout")
		case <-changed:
		}
		snap := b.Snapshot()
		if snap.Error != "" {
			t.Fatal(snap.Error)
		}
		if len(snap.Lines) == 0 {
			continue
		}
		m := snap.Lines[0]
		if m.ID != 7 || m.Sender != "Player_872" || m.Mode != "Team" || !containsHan(m.Text) || strings.Contains(m.Text, m.Sender) {
			t.Fatalf("bad message %+v", m)
		}
		t.Log("chat via loopback and model:", m.Sender, m.Text)
		break
	}
	b.Close()
	if b.healthy(t.Context()) {
		t.Fatal("llama-server left running")
	}
}

func TestBackendGlossaryAndTemplate(t *testing.T) {
	terms := defaultGlossary()
	if len(terms) <= 200 {
		t.Fatalf("glossary %d", len(terms))
	}
	seen := map[string]bool{}
	for _, g := range terms {
		key := strings.ToLower(g.Term)
		if seen[key] || key == "" || g.Meaning == "" {
			t.Fatalf("duplicate or empty preset entry %v", g)
		}
		seen[key] = true
	}
	p := PromptOptions{GameName: "战争雷霆", Glossary: append(make([]GlossaryEntry, 201), terms...)}
	text := "He is afk near D4, HIGH PING! Игра вылетела"
	raw := localPayload(text, "zh", p)
	prompt := raw["prompt"].(string)
	for _, word := range []string{"<｜hy_begin▁of▁sentence｜><｜hy_User｜>", "《战争雷霆》", "high ping 翻译成 延迟太高", "игра вылетела 翻译成 游戏崩了", "afk 翻译成 挂机", text + "<｜hy_EOT｜>"} {
		if !strings.Contains(prompt, word) {
			t.Errorf("missing %q in %s", word, prompt)
		}
	}
	for _, word := range []string{"\nhf 翻译成", "HE 翻译成", "gl 翻译成", "\nвылетело 翻译成"} {
		if strings.Contains(prompt, word) {
			t.Errorf("false match %q", word)
		}
	}
	outgoing := localPrompt("别占点，等我一起", "en", p)
	if !strings.Contains(outgoing, "别占点 翻译成 don't cap") || !strings.Contains(outgoing, "等我一起 翻译成 wait for me to join") || strings.Contains(outgoing, "\n占点 翻译成") || !strings.Contains(outgoing, "将以下文本翻译为英语") {
		t.Fatal(outgoing)
	}
	if !strings.Contains(localPrompt("一起占点", "en", p), "占点 翻译成 capture the point") {
		t.Fatal("missing reverse translation")
	}
	if raw["temperature"] != 0.7 || raw["top_p"] != 0.6 || raw["top_k"] != 20 || raw["repeat_penalty"] != 1.05 || raw["n_predict"] != 256 || raw["cache_prompt"] != false {
		t.Fatal(raw)
	}
}

func TestPresetRestorationAndMatching(t *testing.T) {
	p := baseSettings().Prompt
	if hits := p.matchedTerms("HF wait for me, squad", "zh", true); len(hits) > 0 {
		t.Fatal("hidden terms on cleared glossary", hits)
	}
	p.Glossary = defaultGlossary()
	if hits := p.matchedTerms("@hf HFPlayer it is BRilliant", "zh", true); len(hits) > 0 {
		t.Fatal("handles or partial words", hits)
	}
	if hits := p.matchedTerms("DON'T CAP YET", "zh", true); len(hits) != 1 || hits[0].Meaning != "先别占点" {
		t.Fatal(hits)
	}
	if hits := p.matchedTerms("У МЕНЯ ЛАГАЕТ", "zh", true); len(hits) != 1 || hits[0].Meaning != "卡了" {
		t.Fatal(hits)
	}
	if hits := p.matchedTerms("wait for me", "ja", true); len(hits) != 0 {
		t.Fatal("Chinese hints for Japanese", hits)
	}
	if hits := p.matchedTerms("别占点，等我一起占点", "en", true); len(hits) == 0 {
		t.Fatal("reverse")
	}
	p.Glossary[0].Meaning = "modified"
	if defaultGlossary()[0].Meaning == "modified" {
		t.Fatal("preset was mutated")
	}
}
func TestBackendGameChat(t *testing.T) {
	broken, parseErr := parseGameChat([]byte("[{\"id\":1,\"msg\":\"Hello!\",\"time\":\"?\",\"enemy\":0,\"sender\":null},{\"id\":\"bad\",\"msg\":\"Ignore\"}]"))
	if parseErr != nil || len(broken) != 1 || broken[0].Msg != "Hello!" || broken[0].Time != 0 || broken[0].Enemy {
		t.Fatalf("bad optional fields must not suppress text: %+v %v", broken, parseErr)
	}
	data := "\ufeff[{\"id\":7,\"mode\":\"己\u200b方队友\",\"sender\":\"<color=#123ABC>P</color>\",\"msg\":\"<color=#000000>hello <color=#BBBBBB>world</color></color>\t /t  \\\\tthere\u0001\n again\",\"time\":1.25},]" +
		`{"messages":[{"id":8,"mode":"All","msg":"test","enemy":true},{}]}`
	rows, err := parseGameChat([]byte(data))
	if err != nil || len(rows) != 2 || rows[0].Mode != "Team" || rows[0].Sender != "P" || rows[0].Msg != "hello world there again" || rows[0].Time != 1.25 || !rows[1].Enemy {
		t.Fatalf("%+v %v", rows, err)
	}
	for _, s := range []string{"ATTACK the D point!", "进攻 D 点！", "Внимание на обозначенный сектор! [Б4]", "小黑子露出鸡脚了！看标点！[D5]", "广智救我！！快来掩护！", "Прикройте меня!"} {
		if !isRadio(s) {
			t.Errorf("missed radio %s", s)
		}
	}
	for _, s := range []string{"[D4]", "Cover me behind the bridge", "roger but wait", "need backup near C"} {
		if isRadio(s) {
			t.Errorf("false positive %s", s)
		}
	}
}

func TestBackendChatSession(t *testing.T) {
	var polls atomic.Int32
	var mu sync.Mutex
	var prompts []string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			fmt.Fprint(w, `{"status":"ok"}`)
		case "/gamechat":
			n := polls.Add(1)
			if n == 1 && r.URL.Query().Get("lastId") != "0" {
				t.Error("incorrect first ID")
			}
			if n == 3 {
				fmt.Fprint(w, `[{"id":0,"msg":"第二局"}]`)
				return
			}
			fmt.Fprint(w, `[{"id":7,"mode":"Team","sender":"PlayerA","msg":"Wait for me"},{"id":8,"mode":"All","msg":"Cover me!"},{"id":9,"msg":"已收到"}]`)
		case "/completion":
			var request struct{ Prompt string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			mu.Lock()
			prompts = append(prompts, request.Prompt)
			mu.Unlock()
			fmt.Fprint(w, `{"content":"  译文  "}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()
	cfg := baseSettings()
	cfg.WarThunder.BaseURL = mock.URL
	cfg.WarThunder.FilterRadio = false
	cfg.WarThunder.Pretranslate = false
	cfg.Local.Port = mock.Listener.Addr().(*net.TCPAddr).Port
	cfg.Prompt.OutputMode = "bilingual"
	b := NewBackend(cfg, t.TempDir())
	defer b.Close()
	b.Start(nil)
	wait := func(condition func(ChatSnapshot) bool) ChatSnapshot {
		t.Helper()
		end := time.Now().Add(5 * time.Second)
		for time.Now().Before(end) {
			state := b.Snapshot()
			if condition(state) {
				return state
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out: %+v", b.Snapshot())
		return ChatSnapshot{}
	}
	b.Refresh()
	snap := wait(func(s ChatSnapshot) bool { return len(s.Lines) == 3 && !s.Pending })
	if !snap.Connected || snap.Lines[0].Text != "译文" || snap.Lines[0].Original != "Wait for me" || snap.Lines[0].Sender != "PlayerA" || !snap.Lines[1].Radio || snap.Lines[2].Text != "已收到" {
		t.Fatal(snap)
	}
	b.Refresh()
	wait(func(s ChatSnapshot) bool { return polls.Load() >= 2 && !s.Pending })
	b.Refresh()
	wait(func(s ChatSnapshot) bool { return len(s.Lines) == 1 && s.Lines[0].Text == "第二局" })
	mu.Lock()
	defer mu.Unlock()
	if len(prompts) != 2 || !strings.Contains(prompts[0], "Wait for me") || strings.Contains(prompts[0], "PlayerA") {
		t.Fatal(prompts)
	}
	b.Close()
	b.Close()
	if !b.healthy(t.Context()) {
		t.Fatal("stopped external server")
	}
}

func TestBackendDownloadResumeAndVerify(t *testing.T) {
	const data = "0123456789"
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=4-" {
			t.Error("not resumed")
		}
		w.Header().Set("Content-Range", "bytes 4-9/10")
		w.WriteHeader(206)
		fmt.Fprint(w, data[4:])
	}))
	defer mock.Close()
	b := NewBackend(baseSettings(), t.TempDir())
	defer b.Close()
	name := "sample.bin"
	dest := filepath.Join(b.dir, name)
	if err := os.WriteFile(dest+".part", []byte(data[:4]), 0600); err != nil {
		t.Fatal(err)
	}
	file := assetFile{name, 10, fmt.Sprintf("%x", sha256.Sum256([]byte(data))), []string{mock.URL}}
	var got int64
	err := b.fetchAsset(t.Context(), file, func(name string, n, total int64) { got = n })
	if err != nil || got != 10 || !validAsset(t.Context(), dest, file.digest) {
		t.Fatal(err, got)
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatal("part file leaked")
	}
}
