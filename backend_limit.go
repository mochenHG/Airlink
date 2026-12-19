package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// All translation paths, including the short-lived Test connection backend,
// share one cooldown per provider. No credentials or URL queries are retained.
type providerLimits struct {
	mu     sync.Mutex
	resume map[string]time.Time
}

var cloudLimits = providerLimits{resume: make(map[string]time.Time)}

func scopeFor(u *url.URL) string {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if port := u.Port(); port != "" && !(port == "443" && u.Scheme == "https" || port == "80" && u.Scheme == "http") {
		host += ":" + port
	}
	return host
}

func retryTime(now time.Time, header string) time.Time {
	header = strings.TrimSpace(header)
	if seconds, err := strconv.ParseUint(header, 10, 32); err == nil && seconds > 0 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if date, err := http.ParseTime(header); err == nil && date.After(now) {
		return date
	}
	return now.Add(30 * time.Second)
}

func (l *providerLimits) until(u *url.URL) time.Time {
	host := scopeFor(u)
	l.mu.Lock()
	defer l.mu.Unlock()
	if until, ok := l.resume[host]; ok {
		if time.Now().Before(until) {
			return until
		}
		delete(l.resume, host)
	}
	return time.Time{}
}

func (l *providerLimits) pause(u *url.URL, header string) time.Time {
	host := scopeFor(u)
	until := retryTime(time.Now(), header)
	l.mu.Lock()
	defer l.mu.Unlock()
	if until.After(l.resume[host]) {
		l.resume[host] = until
	}
	return l.resume[host]
}

type rateLimitError struct {
	until  time.Time
	format string
}

func (b *Backend) rateError(until time.Time) *rateLimitError {
	return &rateLimitError{until, b.localize("API HTTP 429 · 服务限流，%d 秒后可重试", "API HTTP 429 · Rate limited. Retry in %ds")}
}

func (e *rateLimitError) Error() string {
	return fmt.Sprintf(e.format, max(1, int((time.Until(e.until)+time.Second-1)/time.Second)))
}
