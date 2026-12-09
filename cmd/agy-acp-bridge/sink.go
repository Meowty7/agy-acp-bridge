package main

// A sink is where a run's output goes: one HTTP response at a time. Runs feed it while
// holding mu; the request's own goroutine drains it (pump), so a slow client never
// blocks the lock. Everything but pump runs with mu held.

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type sink struct {
	stream  bool
	id      string
	created int64
	model   any
	content strings.Builder // non-streaming reply text
	chunks  []string        // SSE text not yet written
	status  int             // non-streaming reply, once ended
	body    string
	ended   bool
	run     *run // run this response is attached to, for client disconnects
	wake    chan struct{}
}

func newSink(stream bool, id string, created int64, model any) *sink {
	s := &sink{stream: stream, id: id, created: created, model: model, wake: make(chan struct{}, 1)}
	if stream {
		s.send(obj{{"role", "assistant"}, {"content", ""}}, nil)
	}
	return s
}

func (s *sink) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *sink) push(chunk string) {
	if !s.ended {
		s.chunks = append(s.chunks, chunk)
		s.signal()
	}
}

func (s *sink) send(delta obj, finish any) {
	s.push("data: " + stringify(obj{
		{"id", s.id}, {"object", "chat.completion.chunk"}, {"created", s.created}, {"model", s.model},
		{"choices", []any{obj{{"index", 0}, {"delta", delta}, {"finish_reason", finish}}}},
	}) + "\n\n")
}

func (s *sink) text(t any) {
	if s.stream {
		s.send(obj{{"content", t}}, nil)
	} else {
		s.content.WriteString(toStr(t))
	}
}

func (s *sink) think(t string) {
	if s.stream {
		s.send(obj{{"reasoning_content", t}}, nil)
	}
}

func (s *sink) tools(calls []queuedCall, u any) {
	if !s.stream {
		return
	}
	arr := make([]any, len(calls))
	for i, c := range calls {
		arr[i] = obj{{"index", i}, {"id", c.id}, {"type", "function"}, {"function", obj{{"name", c.name}, {"arguments", c.args}}}}
	}
	s.send(obj{{"tool_calls", arr}}, nil)
	s.send(obj{}, "tool_calls")
	s.close(u)
}

// close finishes the stream: the usage chunk (context size = last model step's input,
// cached included, so OpenCode can show it), [DONE], end of response.
func (s *sink) close(u any) {
	if truthy(u) {
		s.push("data: " + stringify(obj{
			{"id", s.id}, {"object", "chat.completion.chunk"}, {"created", s.created}, {"model", s.model},
			{"choices", []any{}}, {"usage", toUsage(u)},
		}) + "\n\n")
	}
	s.push("data: [DONE]\n\n")
	s.ended = true
	s.signal()
}

func (s *sink) end(err string, u any) {
	s.endReason(err, u, "stop")
}

func (s *sink) endReason(err string, u any, reason string) {
	if s.ended {
		return
	}
	if s.stream {
		if err != "" {
			s.send(obj{{"content", "[agy error: " + err + "]"}}, nil)
		}
		s.send(obj{}, reason)
		s.close(u)
		return
	}
	if err != "" {
		s.status, s.body = 502, stringify(obj{{"error", obj{{"message", err}}}})
	} else {
		usage := any(obj{{"prompt_tokens", 0}, {"completion_tokens", 0}, {"total_tokens", 0}})
		if truthy(u) {
			usage = toUsage(u)
		}
		s.status, s.body = 200, stringify(obj{
			{"id", s.id}, {"object", "chat.completion"}, {"created", s.created}, {"model", s.model},
			{"choices", []any{obj{{"index", 0}, {"message", obj{{"role", "assistant"}, {"content", s.content.String()}}}, {"finish_reason", reason}}}},
			{"usage", usage},
		})
	}
	s.ended = true
	s.signal()
}

// num0 is `(x || 0)` for a token count.
func num0(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case interface{ Float64() (float64, error) }:
		f, _ := x.Float64()
		return f
	}
	return 0
}

func toUsage(u any) obj {
	in, cache, out := num0(get(u, "input_tokens")), num0(get(u, "cache_read_tokens")), num0(get(u, "output_tokens"))
	return obj{
		{"prompt_tokens", in + cache},
		{"completion_tokens", out},
		{"total_tokens", in + cache + out},
		{"prompt_tokens_details", obj{{"cached_tokens", cache}}},
	}
}

func sendJSON(w http.ResponseWriter, code int, v any) { writeBody(w, code, stringify(v)) }

func writeBody(w http.ResponseWriter, code int, body string) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(code)
	io.WriteString(w, body)
}

// pump writes the sink's output to the response until it ends or the client goes away.
func (s *sink) pump(w http.ResponseWriter, r *http.Request) {
	fl, _ := w.(http.Flusher)
	var interval time.Duration
	var timer *time.Timer
	var idle <-chan time.Time
	if s.stream {
		interval = time.Duration(envNum("AGY_PROXY_KEEPALIVE_MS", 15000)) * time.Millisecond
		if interval > 0 {
			timer = time.NewTimer(interval)
			defer timer.Stop()
			idle = timer.C
		}
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		h.Set("Connection", "keep-alive")
		w.WriteHeader(200)
	}
	keepaliveDue := false
	for {
		mu.Lock()
		chunks, ended, status, body := s.chunks, s.ended, s.status, s.body
		s.chunks = nil
		mu.Unlock()
		if keepaliveDue && len(chunks) == 0 && !ended {
			chunks = []string{": keepalive\n\n"}
		}
		keepaliveDue = false
		for _, c := range chunks {
			if _, err := io.WriteString(w, c); err != nil {
				s.gone()
				return
			}
		}
		if len(chunks) > 0 && fl != nil {
			fl.Flush()
		}
		if ended {
			if !s.stream {
				writeBody(w, status, body)
			}
			return
		}
		if timer != nil && len(chunks) > 0 {
			timer.Reset(interval)
		}
		select {
		case <-idle:
			keepaliveDue = true
		case <-s.wake:
		case <-r.Context().Done():
			s.gone()
			return
		}
	}
}

// gone is the client hanging up: stop the run that is still feeding this response.
func (s *sink) gone() {
	mu.Lock()
	defer mu.Unlock()
	if s.run != nil && s.run.sink == s {
		s.run.onClose()
	}
}
