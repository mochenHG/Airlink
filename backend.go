package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type ChatLine struct {
	ID                           int
	Mode, Sender, Text, Original string
	Enemy, Radio                 bool
	ElapsedMs                    int64
}

type ChatSnapshot struct {
	Lines              []ChatLine
	Connected, Pending bool
	Error              string
}

type Backend struct {
	settings             Settings
	dir                  string
	ctx                  context.Context
	cancel               context.CancelFunc
	localHTTP            *http.Client
	chatWake             chan struct{}
	startOnce, closeOnce sync.Once
	mu                   sync.RWMutex
	snapshot             ChatSnapshot
	pretranslate         bool
	refreshRequested     bool

	// A single CPU inference can run at a time. It also owns server creation
	// and shutdown. Waiting callers can be cancelled while queued.
	inference chan struct{}
	child     *llamaProcess
}

func NewBackend(s Settings, localDir string) *Backend {
	s.Prompt.Glossary = slices.Clone(s.Prompt.Glossary)
	if s.Local.Port < 1 || s.Local.Port > 65535 {
		s.Local.Port = 19911
	}
	if s.Local.ContextSize < 512 {
		s.Local.ContextSize = 2048
	}
	if s.WarThunder.RecentCount <= 0 {
		s.WarThunder.RecentCount = 6
	}
	if s.WarThunder.BaseURL == "" {
		s.WarThunder.BaseURL = "http://127.0.0.1:8111"
	}
	if path, err := filepath.Abs(localDir); err == nil {
		localDir = path
	}
	ctx, cancel := context.WithCancel(context.Background())
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Backend{
		settings: s, dir: localDir, ctx: ctx, cancel: cancel,
		chatWake: make(chan struct{}, 1), pretranslate: s.WarThunder.Pretranslate,
		inference: make(chan struct{}, 1),
		localHTTP: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func (b *Backend) localize(zh, en string) string {
	return b.settings.tr(zh, en)
}

func (b *Backend) Start(onChange func()) {
	b.startOnce.Do(func() {
		if b.settings.WarThunder.Enabled && b.ctx.Err() == nil {
			go b.runChat(onChange)
			b.wakeChat()
		}
	})
}

// Changing just the timing keeps this match's IDs, cached results and engine.
// Only Refresh authorizes a new batch when background translation is off.
func (b *Backend) SetPretranslate(enabled bool) {
	b.mu.Lock()
	b.pretranslate = enabled
	b.mu.Unlock()
	b.wakeChat()
}

func (b *Backend) Refresh() {
	if !b.settings.WarThunder.Enabled || b.ctx.Err() != nil {
		return
	}
	b.mu.Lock()
	b.refreshRequested = true
	if !b.pretranslate || !b.snapshot.Connected && b.snapshot.Error == "" {
		b.snapshot.Pending = true
		b.snapshot.Error = ""
	}
	b.mu.Unlock()
	b.wakeChat()
}

func (b *Backend) wakeChat() {
	select {
	case b.chatWake <- struct{}{}:
	default:
	}
}

func (b *Backend) Snapshot() ChatSnapshot {
	b.mu.RLock()
	defer b.mu.RUnlock()
	s := b.snapshot
	s.Lines = slices.Clone(s.Lines)
	return s
}

func (b *Backend) Close() {
	b.closeOnce.Do(func() {
		b.cancel()
		b.inference <- struct{}{}
		defer func() { <-b.inference }()
		b.stopServer()
		b.localHTTP.CloseIdleConnections()
	})
}

// Combine per-operation cancellation with application shutdown without a
// goroutine remaining around for every completed translation.
func (b *Backend) operation(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(b.ctx, cancel)
	if b.ctx.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}

func (b *Backend) Translate(ctx context.Context, text string, input bool) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New(b.localize("原文为空，请先输入消息", "Type a message first."))
	}
	ctx, cancel := b.operation(ctx)
	defer cancel()
	// The source (gamechat or OCR) never overrides the selected engine.
	if !b.settings.Local.Enabled {
		return b.cloud(ctx, cloudTextMessages(b.settings, text, input))
	}
	target := b.settings.Prompt.TargetLanguage
	if input {
		target = b.settings.Prompt.InputTargetLanguage
	}
	out, err := b.localTranslate(ctx, text, target)
	if errors.Is(err, errBadLocalResult) {
		if !input {
			return text, nil
		}
		return "", errors.New(b.localize("本地模型返回异常，请修改原文后重试", "Invalid model response. Rephrase and retry."))
	}
	return out, err
}

func (b *Backend) TranslateImage(ctx context.Context, png []byte) (string, error) {
	if b.settings.Local.Enabled || b.settings.API.requiresOCR() {
		return "", errors.New(b.localize("该引擎需要先在本机识别文字。", "This engine requires local OCR before translation."))
	}
	if len(png) == 0 {
		return "", errors.New(b.localize("截图为空", "Screenshot is empty"))
	}
	ctx, cancel := b.operation(ctx)
	defer cancel()
	return b.cloud(ctx, cloudImageMessages(b.settings, png))
}

func (b *Backend) Test(ctx context.Context) error {
	ctx, cancel := b.operation(ctx)
	defer cancel()
	if b.settings.Local.Enabled {
		_, err := b.localTranslate(ctx, "Good luck!", "zh")
		return err
	}
	_, err := b.cloud(ctx, cloudProbeMessages())
	return err
}

func (b *Backend) readChat(ctx context.Context, lastID int) ([]rawChat, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	url := strings.TrimRight(b.settings.WarThunder.BaseURL, "/") + "/gamechat?lastId=" + strconv.Itoa(lastID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := b.localHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return parseGameChat(data)
}

type chatPoll struct {
	batch []rawChat
	err   error
}

type chatResult struct {
	line       ChatLine
	generation int
	err        error
}

// The session loop owns the match cache. Polling and model requests run
// independently, and only immutable snapshots cross over to the UI.
func (b *Backend) runChat(changed func()) {
	opts := b.settings.WarThunder
	prompt := b.settings.Prompt
	var lastID, failures, generation int
	var connected, polling, working, queued bool
	var errText string
	var limited *rateLimitError
	var recent, finished []ChatLine
	seen := map[int]bool{}
	done := map[int]bool{}
	failed := map[int]bool{}
	pollingResults := make(chan chatPoll, 1)
	translations := make(chan chatResult, 1)
	round, stopRound := context.WithCancel(b.ctx)
	defer func() { stopRound() }()
	reset := func() {
		stopRound()
		round, stopRound = context.WithCancel(b.ctx)
		generation++
		lastID = 0
		clear(seen)
		clear(done)
		clear(failed)
		recent, finished = nil, nil
		errText = ""
	}
	// Keep both lists ordered and bounded. Remember completed IDs for the
	// entire match, including messages no longer visible on screen.
	remember := func(lines []ChatLine, line ChatLine) []ChatLine {
		n := sort.Search(len(lines), func(i int) bool { return lines[i].ID >= line.ID })
		lines = slices.Insert(lines, n, line)
		if len(lines) > opts.RecentCount {
			lines = lines[1:]
		}
		return lines
	}
	var timer *time.Ticker
	var ticks <-chan time.Time
	var manualBatch bool
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		tick := false
		select {
		case <-b.ctx.Done():
			return
		case <-ticks:
			tick = true
		case <-b.chatWake:
		case result := <-pollingResults:
			polling = false
			if result.err != nil {
				failures++
				connected = false
				if failures == 2 {
					reset()
				}
				errText = fmt.Sprintf(b.localize("未检测到战雷对局（%s 未响应）", "No match detected (%s did not respond)"), b.settings.WarThunder.BaseURL)
			} else {
				if !connected {
					errText = ""
				}
				connected = true
				failures = 0
				newest := -1
				for _, m := range result.batch {
					newest = max(newest, *m.ID)
				}
				if newest >= 0 && newest < lastID {
					reset()
				}
				for _, m := range result.batch {
					id := *m.ID
					lastID = max(lastID, id)
					if seen[id] || m.Msg == "" {
						continue
					}
					seen[id] = true
					radio := isRadio(m.Msg)
					if radio && opts.FilterRadio {
						continue
					}
					line := ChatLine{ID: id, Mode: m.Mode, Sender: m.Sender, Text: m.Msg, Enemy: m.Enemy, Radio: radio}
					recent = remember(recent, line)
					if prompt.OutputMode == "ocr" || (opts.SkipChinese && prompt.TargetLanguage == "zh" && isChineseMessage(m.Msg)) {
						done[id] = true
						finished = remember(finished, line)
					}
				}
			}
		case result := <-translations:
			working = false
			if result.generation == generation {
				if result.err != nil {
					// Keep unfinished lines eligible after the cooldown. The
					// 8111 poll itself is local and continues uninterrupted.
					if !errors.As(result.err, &limited) {
						for _, m := range recent {
							if !done[m.ID] {
								failed[m.ID] = true
							}
						}
					}
					if connected {
						errText = result.err.Error()
					}
				} else {
					done[result.line.ID] = true
					finished = remember(finished, result.line)
					if connected {
						errText = ""
					}
				}
			}
		}
		if b.ctx.Err() != nil {
			return
		}
		// Read the latest choice even when a poll or translation finished at
		// the same time as Save. An in-flight result may still be cached, but
		// switching to manual must not start the next queued translation.
		b.mu.Lock()
		auto, request := b.pretranslate, b.refreshRequested
		b.refreshRequested = false
		b.mu.Unlock()
		starting := auto && timer == nil
		if starting {
			timer = time.NewTicker(time.Second)
			ticks = timer.C
			manualBatch = false
		} else if !auto && timer != nil {
			timer.Stop()
			timer, ticks = nil, nil
			queued = false
		}
		if request {
			clear(failed)
			errText = ""
			manualBatch = !auto
			queued = manualBatch
		}
		// At most one follow-up read can be queued by repeated keypresses.
		backgroundPoll := auto && (starting || tick || (request && !connected))
		if !polling && (queued || backgroundPoll) {
			polling, queued = true, false
			go func(id int) {
				messages, err := b.readChat(b.ctx, id)
				pollingResults <- chatPoll{messages, err}
			}(lastID)
		}
		if limited != nil {
			if !time.Now().Before(limited.until) {
				limited = nil
				if connected {
					errText = ""
				}
			} else if connected {
				errText = limited.Error()
			}
		}
		if tick && auto && !request {
			continue
		}
		next := -1
		for i := len(recent) - 1; i >= 0; i-- {
			m := recent[i]
			if done[m.ID] || failed[m.ID] {
				continue
			}
			if next < 0 || !m.Radio {
				next = i
			}
			if !m.Radio {
				break
			}
		}
		canTranslate := limited == nil && (auto || (manualBatch && !polling))
		if connected && next >= 0 && !working && canTranslate {
			working = true
			go func(ctx context.Context, version int, line ChatLine) {
				begin := time.Now()
				translated, err := b.Translate(ctx, line.Text, false)
				if prompt.OutputMode == "bilingual" && translated != line.Text {
					line.Original = line.Text
				}
				line.Text = translated
				line.ElapsedMs = time.Since(begin).Milliseconds()
				translations <- chatResult{line, version, err}
			}(round, generation, recent[next])
		}
		pending := limited == nil && (auto || manualBatch) && ((connected && next >= 0) || polling)
		if !pending {
			manualBatch = false
		}
		b.mu.Lock()
		prev := b.snapshot
		notify := prev.Connected != connected || prev.Pending != pending || prev.Error != errText || !slices.Equal(prev.Lines, finished)
		if notify {
			b.snapshot = ChatSnapshot{Lines: slices.Clone(finished), Connected: connected, Pending: pending, Error: errText}
		}
		b.mu.Unlock()
		if notify && changed != nil {
			changed()
		}
	}
}

func isChineseMessage(text string) bool {
	return containsHan(text) && strings.IndexFunc(text, func(r rune) bool {
		return unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hiragana, r)
	}) < 0
}
