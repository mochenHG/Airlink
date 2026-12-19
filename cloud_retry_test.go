package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestCloudTransientFailureLimit(t *testing.T) {
	for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var n atomic.Int32
			s := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
				if n.Add(1) == 1 || status == http.StatusServiceUnavailable {
					w.WriteHeader(status)
					return
				}
				io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
			})
			b := NewBackend(s, t.TempDir())
			defer b.Close()
			text, err := b.Translate(t.Context(), "Hi", false)
			if n.Load() != 2 {
				t.Fatalf("attempts: %d", n.Load())
			}
			if status == http.StatusBadGateway && (err != nil || text != "ok") {
				t.Fatal("second response lost", err)
			}
			if status == http.StatusServiceUnavailable && (err == nil || text != "") {
				t.Fatal("unexpected result for repeated failure")
			}
		})
	}
}

func TestCloudRetryStopsWithContext(t *testing.T) {
	var calls atomic.Int32
	first := make(chan struct{}, 1)
	s := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			first <- struct{}{}
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() { _, err := b.Translate(ctx, "Test", false); done <- err }()
	select {
	case <-first:
		stop()
	case <-time.After(3 * time.Second):
		t.Fatal("no request")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || calls.Load() != 1 {
			t.Fatal("cancellation did not stop retries", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation not observed")
	}
}
