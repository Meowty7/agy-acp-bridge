package main

import (
	"strings"
	"testing"
)

func TestACPStructuredErrorAfterPartialAnswer(t *testing.T) {
	for mode, code := range map[string]int{"lateauth": 401, "inlineauth": 403, "latequota": 429} {
		t.Run(mode, func(t *testing.T) {
			e := startACP(t)
			raw := postH(e, "k", body("["+um("MODE:"+mode)+"]", ""), "X-Agy-Structured-Errors", "1")
			r := parseReply(t, raw)
			if strings.TrimSpace(r.text) != "partial answer" || r.finish != "" || strings.Contains(raw, "PRIVATE_LATE") {
				t.Fatalf("unexpected response: bytes=%d finish=%q", len(r.text), r.finish)
			}
			if got := errInt(sseError(t, raw), "code"); got != code {
				t.Fatalf("got %d; want %d", got, code)
			}
			if strings.Contains(raw, "SECRET_PLAN_DETAIL") {
				t.Error("agy's quota text reached the client")
			}
			if code != 429 { // agy ends the prompt itself when the quota is gone
				e.waitLog("EV cancel fake-1")
			}
		})
	}
}

func TestACPRecoveredAnswerBeginningWithWarning(t *testing.T) {
	for _, answer := range []string{"⚠ careful", "⚠ WARNING: " + strings.Repeat("x", 350)} {
		s := newSink(false, "test", 1, "m")
		r := &run{sink: s, asess: &asess{id: "fake"}, opts: startOpts{structured: true}}
		r.acpText("⚠ API error (attempt 1): RESOURCE_EXHAUSTED (code 429): private\n")
		r.acpText("⚠")
		r.acpText(strings.TrimPrefix(answer, "⚠"))
		msg, code := r.acpSettle()
		if msg != "" || code != 0 || s.content.String() != answer || r.failures != 1 {
			t.Errorf("lost recovered warning: code=%d bytes=%d failures=%d", code, s.content.Len(), r.failures)
		}
	}
}

func TestACPWarningBeforeToolAndExplicitContinuation(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	u := um("MODE:warntoolauth")
	first := parseReply(t, postH(e, "k", body("["+u+"]", toolsA), "X-Agy-Structured-Errors", "1"))
	if first.text != "⚠ careful" || len(first.calls) != 1 {
		t.Errorf("warning before tool lost: bytes=%d calls=%d", len(first.text), len(first.calls))
	}
	if len(first.calls) != 1 {
		return
	}
	msgs := "[" + u + "," + assistantCalls(first.calls) + "," + toolJSON(first.calls[0].id, "result") + "]"
	raw := postH(e, "k", body(msgs, toolsA), "X-Agy-Request-Kind", "primary", "X-Agy-Structured-Errors", "1")
	if errInt(sseError(t, raw), "code") != 403 {
		t.Fatal("missing 403 on continuation")
	}
	waitLogSub(t, logs, "failures=1")
	if !strings.Contains(logs(), "turn kind=primary") {
		t.Error("continuation ignored the explicit request kind")
	}
}
