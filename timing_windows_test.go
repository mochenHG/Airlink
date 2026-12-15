package main

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// The mock serves both 8111 and the cloud endpoint. No real game or API key.
func TestTranslationTimingSaveAndCache(t *testing.T) {
	var available, polls, calls atomic.Int32
	available.Store(1)
	s := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gamechat":
			polls.Add(1)
			last, err := strconv.Atoi(r.URL.Query().Get("lastId"))
			if err != nil {
				t.Error(err)
			}
			n := int(available.Load())
			io.WriteString(w, "[")
			for i := last + 1; i <= n; i++ {
				if i > last+1 {
					io.WriteString(w, ",")
				}
				fmt.Fprintf(w, `{"id":%d,"msg":"message number %d"}`, i, i)
			}
			io.WriteString(w, "]")
		case "/v1/chat/completions":
			calls.Add(1)
			io.WriteString(w, `{"choices":[{"message":{"content":"译文"}}]}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	s.WarThunder.Pretranslate = false
	s.normalize()
	dir := t.TempDir()
	b := NewBackend(s, dir)
	a := &desktop{demo: true, s: s, path: filepath.Join(dir, "settings.json"), local: dir, backend: b}
	defer func() { a.backend.Close() }()
	b.Start(nil)
	save := func(auto bool) {
		t.Helper()
		next := a.s
		next.WarThunder.Pretranslate = auto
		a.handle(request{Action: "save", Settings: next})
		stored, err := loadSettings(a.path)
		if err != nil || stored.WarThunder.Pretranslate != auto || a.backend != b {
			t.Fatalf("save timing %t lost setting or session: %v", auto, err)
		}
	}
	idle := func() {
		t.Helper()
		before, billed := polls.Load(), calls.Load()
		time.Sleep(1150 * time.Millisecond)
		if polls.Load() != before || calls.Load() != billed || b.Snapshot().Pending {
			t.Fatalf("manual mode ran without a keypress: polls %d -> %d, calls %d -> %d", before, polls.Load(), billed, calls.Load())
		}
	}
	wait := func(n int) {
		t.Helper()
		waitCloudChat(t, b, func(s ChatSnapshot) bool {
			return s.Connected && !s.Pending && len(s.Lines) == n && s.Error == ""
		})
		if cost := calls.Load(); cost != int32(n) {
			t.Fatalf("expected one request per distinct message, got %d for %d", cost, n)
		}
	}

	idle()
	if polls.Load() != 0 || calls.Load() != 0 {
		t.Fatal("attempted chat or cloud access before the first overlay request")
	}
	b.Refresh()
	wait(1)
	b.Refresh()
	wait(1)
	available.Store(2)
	save(true)
	wait(2) // switches immediately, without a keypress
	available.Store(3)
	wait(3) // subsequent automatic poll
	save(false)
	available.Store(4)
	idle()
	b.Refresh()
	wait(4)
}

func TestTranslationTimingStopQueuedRequests(t *testing.T) {
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	s := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gamechat":
			io.WriteString(w, `[{"id":1,"msg":"first message"},{"id":2,"msg":"second message"}]`)
		case "/v1/chat/completions":
			if calls.Add(1) == 1 {
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			io.WriteString(w, `{"choices":[{"message":{"content":"译文"}}]}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	s.WarThunder.Pretranslate = true
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	b.Start(nil)
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		close(release)
		t.Fatal("no initial background request")
	}
	b.SetPretranslate(false)
	close(release)
	waitCloudChat(t, b, func(s ChatSnapshot) bool { return len(s.Lines) == 1 && !s.Pending })
	if calls.Load() != 1 {
		t.Fatal("queued work should pause until the overlay opens")
	}
	b.Refresh()
	waitCloudChat(t, b, func(s ChatSnapshot) bool { return len(s.Lines) == 2 && !s.Pending })
	if calls.Load() != 2 {
		t.Fatal("in-flight translation was billed twice")
	}
}

func TestTranslationTimingStopDuringPoll(t *testing.T) {
	var polls, calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	s := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gamechat":
			if polls.Add(1) == 1 {
				close(started)
				<-release
			}
			io.WriteString(w, `[{"id":1,"msg":"delayed message"}]`)
		case "/v1/chat/completions":
			calls.Add(1)
			io.WriteString(w, `{"choices":[{"message":{"content":"译文"}}]}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	s.WarThunder.Pretranslate = true
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	b.Start(nil)
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		close(release)
		t.Fatal("no initial background poll")
	}
	b.SetPretranslate(false)
	close(release)
	waitCloudChat(t, b, func(s ChatSnapshot) bool { return s.Connected && !s.Pending })
	if calls.Load() != 0 {
		t.Fatal("a delayed 8111 response triggered translation after switching to manual")
	}
	b.Refresh()
	waitCloudChat(t, b, func(s ChatSnapshot) bool { return len(s.Lines) == 1 && !s.Pending })
	if polls.Load() != 2 || calls.Load() != 1 {
		t.Fatal("expected one fresh poll and one translation after opening the overlay")
	}
}
