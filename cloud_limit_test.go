package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPIWebsiteIsRejectedBeforeSecrets(t *testing.T) {
	s := baseSettings()
	s.Local.Enabled = false
	for _, base := range []string{"https://platform.deepseek.com/api_keys", "https://Platform.DeepSeek.Com.:443/API_keys?tab=1", "https://chat.deepseek.com/", "http://api.deepseek.com", "https://api.deepseek.com/api_keys", "https://api-docs.deepseek.com/zh-cn/"} {
		s.API.BaseURL = base
		b := NewBackend(s, t.TempDir())
		// No key is present. An address error must take priority over a key error.
		err := b.Test(t.Context())
		b.Close()
		if err == nil || !strings.Contains(err.Error(), defaultCloudURL) {
			t.Fatalf("not blocked: %s %v", base, err)
		}
	}
	for _, base := range []string{"https://api.deepseek.com", "https://api.deepseek.com/v1/", "https://api.deepseek.com/chat/completions", "https://gateway.example.org/provider/v1"} {
		s.API.BaseURL = base
		if _, err := s.cloudURL(); err != nil {
			t.Error(err)
		}
	}
}

func TestRetryAfterValues(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for val, want := range map[string]time.Duration{"1": time.Second, " 95 ": 95 * time.Second, "": 30 * time.Second, "invalid": 30 * time.Second, "0": 30 * time.Second, "-13": 30 * time.Second, now.Add(time.Minute).Format(http.TimeFormat): time.Minute, now.Add(-time.Minute).Format(http.TimeFormat): 30 * time.Second} {
		if got := retryTime(now, val).Sub(now); got != want {
			t.Errorf("header %q: %s", val, got)
		}
	}
}

func TestRateLimitSharedAndExpires(t *testing.T) {
	var calls atomic.Int32
	s := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "61")
			w.WriteHeader(429)
			return
		}
		io.WriteString(w, "{\"choices\":[{\"message\":{\"content\":\"ok\"}}]}")
	})
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	oneOff := NewBackend(s, t.TempDir())
	defer oneOff.Close()
	var rate *rateLimitError
	err := oneOff.Test(t.Context())
	if !errors.As(err, &rate) || time.Until(rate.until) < 59*time.Second || calls.Load() != 1 {
		t.Fatal("first response", err, calls.Load())
	}
	for _, input := range []bool{false, true} {
		if _, err = b.Translate(t.Context(), "hello", input); !errors.As(err, &rate) {
			t.Fatal(err)
		}
	}
	if err = b.Test(t.Context()); !errors.As(err, &rate) || calls.Load() != 1 {
		t.Fatal("test button bypass", err)
	}
	other := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "{\"choices\":[{\"message\":{\"content\":\"ok\"}}]}")
	})
	another := NewBackend(other, t.TempDir())
	defer another.Close()
	if err = another.Test(t.Context()); err != nil {
		t.Fatal("unrelated provider blocked", err)
	}
	url, _ := s.cloudURL()
	if got := cloudLimits.pause(url, "1"); got.Before(rate.until) {
		t.Fatal("shortened existing delay")
	}
	cloudLimits.mu.Lock()
	cloudLimits.resume[scopeFor(url)] = time.Now().Add(-time.Millisecond)
	cloudLimits.mu.Unlock()
	if err = b.Test(t.Context()); err != nil || calls.Load() != 2 {
		t.Fatal("did not resume", err)
	}
}

func TestAutoChatWaitsForRateLimit(t *testing.T) {
	var calls atomic.Int32
	s := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gamechat" {
			io.WriteString(w, "[{\"id\":5,\"msg\":\"hello\"}]")
			return
		}
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			return
		}
		io.WriteString(w, "{\"choices\":[{\"message\":{\"content\":\"你好\"}}]}")
	})
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	b.Start(nil)
	waitCloudChat(t, b, func(s ChatSnapshot) bool { return strings.Contains(s.Error, "429") && !s.Pending })
	b.Refresh()
	waitCloudChat(t, b, func(s ChatSnapshot) bool { return len(s.Lines) == 1 && s.Error == "" })
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
