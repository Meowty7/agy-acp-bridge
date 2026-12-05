package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type keepaliveRecorder struct {
	*httptest.ResponseRecorder
	frames chan string
	offset int
}

func TestNoDeadlineOnStreamingResponse(t *testing.T) {
	if timeout := newServer().WriteTimeout; timeout != 0 {
		t.Fatalf("server imposes a write deadline of %s on long-running streams", timeout)
	}
}

func (w *keepaliveRecorder) Flush() {
	w.ResponseRecorder.Flush()
	w.frames <- string(w.Body.Bytes()[w.offset:])
	w.offset = w.Body.Len()
}

func TestKeepaliveDisconnect(t *testing.T) {
	t.Setenv("AGY_PROXY_KEEPALIVE_MS", "1")
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
		w := httptest.NewRecorder()
		s := newSink(true, "id", 0, "model")
		done := make(chan struct{})
		go func() {
			s.pump(w, req)
			close(done)
		}()
		time.Sleep(2 * time.Millisecond)
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("response pump still running after disconnect")
		}
	})
}

func TestKeepalive(t *testing.T) {
	for _, tc := range []struct {
		name, setting string
		stream        bool
		interval      time.Duration
		wantComments  bool
	}{
		{"default", "", true, 15 * time.Second, true},
		{"custom", "20", true, 20 * time.Millisecond, true},
		{"off", "0", true, time.Minute, false},
		{"json", "20", false, time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AGY_PROXY_KEEPALIVE_MS", tc.setting)
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				req := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
				w := &keepaliveRecorder{ResponseRecorder: httptest.NewRecorder(), frames: make(chan string, 16)}
				s := newSink(tc.stream, "id", 0, "model")
				go s.pump(w, req)
				synctest.Wait()
				if tc.stream {
					if frame := <-w.frames; !strings.Contains(frame, `"role":"assistant"`) {
						t.Fatalf("unexpected opening frame: %q", frame)
					}
				}

				time.Sleep(tc.interval / 2)
				mu.Lock()
				s.text("hello")
				mu.Unlock()
				synctest.Wait()
				if tc.stream {
					if frame := <-w.frames; !strings.Contains(frame, `"content":"hello"`) {
						t.Fatalf("unexpected content frame: %q", frame)
					}
				}
				time.Sleep(tc.interval - time.Nanosecond)
				synctest.Wait()
				if len(w.frames) != 0 {
					t.Fatal("response changed before idle interval elapsed")
				}
				time.Sleep(tc.interval + time.Nanosecond)
				synctest.Wait()
				if tc.wantComments {
					if got := len(w.frames); got != 2 {
						t.Fatalf("got %d keepalive flushes, want 2", got)
					}
					for range 2 {
						if frame := <-w.frames; frame != ": keepalive\n\n" {
							t.Fatalf("unexpected keepalive: %q", frame)
						}
					}
				}
				if len(w.frames) != 0 {
					t.Fatal("unexpected idle flush")
				}
				mu.Lock()
				s.end("", nil)
				mu.Unlock()
				time.Sleep(tc.interval * 2)
				synctest.Wait()
				if tc.stream && !strings.HasSuffix(w.Body.String(), "data: [DONE]\n\n") {
					t.Fatal("missing terminal [DONE] frame")
				}
				if !tc.stream && w.Body.String() != s.body {
					t.Fatal("non-streaming body contains extra bytes")
				}
			})
		})
	}
}
