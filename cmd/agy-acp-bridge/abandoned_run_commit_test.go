package main

import (
	"fmt"
	"strings"
	"testing"
)

func seqPromptMsgRange(start, count int) string {
	calls := make([]string, count)
	for i := 0; i < count; i++ {
		calls[i] = fmt.Sprintf(`alpha|{"n":%d}`, start+i)
	}
	return um("MODE:tool SEQ <<" + strings.Join(calls, ";;") + ">>")
}

func seqPromptMsg(count int) string {
	return seqPromptMsgRange(1, count)
}

// runToolLoop drives a sequential tool loop up to its final waiting call, returning
// the history strings up to and including the final assistant tool_calls message, and
// the final waiting calls slice.
func runToolLoop(t *testing.T, e *acpEnv, key, prefix, loopUser string, steps int, tools string) ([]string, []queuedCall) {
	t.Helper()
	var parts []string
	if prefix != "" {
		parts = append(parts, prefix)
	}
	parts = append(parts, loopUser)

	r := parseReply(t, e.post(key, body("["+strings.Join(parts, ",")+"]", tools)))
	for step := 1; step < steps; step++ {
		if r.finish != "tool_calls" || len(r.calls) != 1 {
			t.Fatalf("step %d: expected 1 tool_call, got %+v", step, r)
		}
		parts = append(parts, assistantCalls(r.calls), toolJSON(r.calls[0].id, fmt.Sprintf("R%d", step)))
		r = parseReply(t, e.post(key, body("["+strings.Join(parts, ",")+"]", tools)))
	}
	if r.finish != "tool_calls" || len(r.calls) != 1 {
		t.Fatalf("final step %d: expected 1 waiting tool_call, got %+v", steps, r)
	}
	parts = append(parts, assistantCalls(r.calls))
	return parts, r.calls
}

func TestACPAbandonedRunCommitsDeliveredToolLoopOnCommittedSession(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)

	u0, a0 := um("MODE:echo <<init>>"), am("init")
	if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" || r0.finish != "stop" {
		t.Fatalf("init failed: %+v", r0)
	}

	parts, waiting := runToolLoop(t, e, "k", u0+","+a0, seqPromptMsg(4), 4, toolsA)
	// Interrupt while call 4 is waiting: include call 4's tool result and a new user message.
	u2 := um("MODE:echo <<after-interrupt>>")
	parts = append(parts, toolJSON(waiting[0].id, "R4"), u2)
	r := parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
	if r.finish != "stop" || r.text != "after-interrupt" {
		t.Fatalf("post-interrupt reply = %+v\nlogs:\n%s", r, logs())
	}
	e.waitLog("EV cancel fake-1")

	if ns := e.in("session/new"); len(ns) != 1 {
		t.Fatalf("expected 1 session/new (same session), got %d\nlogs:\n%s", len(ns), logs())
	}
	prompts := e.in("session/prompt")
	if len(prompts) != 3 {
		t.Fatalf("expected 3 session/prompt calls, got %d: %q", len(prompts), promptTexts(e))
	}
	for i, p := range prompts {
		if sid := toStr(get(p, "sessionId")); sid != "fake-1" {
			t.Errorf("prompt %d sessionId = %q, want fake-1", i, sid)
		}
	}
	lastPrompt := promptTexts(e)[2]
	if !strings.Contains(lastPrompt, "R4") || !strings.Contains(lastPrompt, "after-interrupt") {
		t.Errorf("last prompt missing waiting result or new user message: %q", lastPrompt)
	}
	for _, unwanted := range []string{"R1", "R2", "R3", `"n":1`, `"n":2`, `"n":3`, `"n":4`, "MODE:tool"} {
		if strings.Contains(lastPrompt, unwanted) {
			t.Errorf("last prompt must not replay %q: %q", unwanted, lastPrompt)
		}
	}
	if !strings.Contains(logs(), "abandoned run acp fake-1: committed 9/12 messages already in agy\n") {
		t.Errorf("expected commit log in:\n%s", logs())
	}
}

func TestACPAbandonedRunCommitsBrandNewPrimedSessionAndSurvivesSecondInterruption(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)

	// Brand-new session primed with prior history in the interrupted turn (never committed).
	u0, a0 := um("prior user"), am("prior assistant")
	parts, waiting1 := runToolLoop(t, e, "k", u0+","+a0, seqPromptMsg(2), 2, toolsA)

	// First interruption while call 2 is waiting: starts a new tool loop on the resumed session.
	u2 := seqPromptMsgRange(3, 2)
	parts = append(parts, toolJSON(waiting1[0].id, "R2"), u2)
	r2 := parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
	e.waitLog("EV cancel fake-1")
	if r2.finish != "tool_calls" || len(r2.calls) != 1 {
		t.Fatalf("after 1st interruption expected tool_calls, got %+v\nlogs:\n%s", r2, logs())
	}
	if ns := e.in("session/new"); len(ns) != 1 {
		t.Fatalf("1st interruption created a new session: %d\nlogs:\n%s", len(ns), logs())
	}
	if strings.Contains(logs(), "history_shorter") {
		t.Fatalf("unexpected history_shorter:\n%s", logs())
	}

	// Continue tool loop in turn 2 (deliver R3, wait on call 4), then interrupt a second time.
	parts = append(parts, assistantCalls(r2.calls), toolJSON(r2.calls[0].id, "R3"))
	r2b := parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
	if r2b.finish != "tool_calls" || len(r2b.calls) != 1 {
		t.Fatalf("turn 2 step 2 expected tool_calls, got %+v\nlogs:\n%s", r2b, logs())
	}
	u3 := um("MODE:echo <<after-second>>")
	parts = append(parts, assistantCalls(r2b.calls), toolJSON(r2b.calls[0].id, "R4"), u3)
	r3 := parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
	if r3.finish != "stop" || r3.text != "after-second" {
		t.Fatalf("after 2nd interruption = %+v\nlogs:\n%s", r3, logs())
	}
	if ns := e.in("session/new"); len(ns) != 1 {
		t.Fatalf("2nd interruption created a new session: %d\nlogs:\n%s", len(ns), logs())
	}

	pts := promptTexts(e)
	if len(pts) != 3 {
		t.Fatalf("expected 3 prompts across both interruptions, got %d: %q", len(pts), pts)
	}
	if !strings.Contains(pts[1], "R2") || strings.Contains(pts[1], "prior user") || strings.Contains(pts[1], "R1") {
		t.Errorf("prompt after 1st interruption sent wrong delta: %q", pts[1])
	}
	if !strings.Contains(pts[2], "R4") || !strings.Contains(pts[2], "after-second") || strings.Contains(pts[2], "R2") || strings.Contains(pts[2], "R3") {
		t.Errorf("prompt after 2nd interruption sent wrong delta: %q", pts[2])
	}
}

func TestACPAbandonedRunUnsafeCasesKeepOldBehavior(t *testing.T) {
	t.Run("different key", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)

		u0, a0 := um("MODE:echo <<init>>"), am("init")
		if r0 := parseReply(t, e.post("k1", body("["+u0+"]", toolsA))); r0.text != "init" {
			t.Fatalf("init failed: %+v", r0)
		}
		parts, waiting := runToolLoop(t, e, "k1", u0+","+a0, seqPromptMsg(2), 2, toolsA)
		parts = append(parts, toolJSON(waiting[0].id, "R2"), um("MODE:echo <<other-key>>"))

		r := parseReply(t, e.post("k2", body("["+strings.Join(parts, ",")+"]", toolsA)))
		if r.finish == "" {
			t.Fatalf("empty reply: %+v", r)
		}
		e.waitLog("EV cancel fake-1")

		if strings.Contains(logs(), "abandoned run ") && strings.Contains(logs(), "committed") {
			t.Errorf("different key must not commit:\n%s", logs())
		}
		if ns := e.in("session/new"); len(ns) != 2 {
			t.Errorf("different key should open a new session, got %d", len(ns))
		}
		mu.Lock()
		k1Convs := append([]conv(nil), sessions["k1"]...)
		mu.Unlock()
		if len(k1Convs) != 1 || len(k1Convs[0].hashes) != 1 {
			t.Errorf("k1 committed hashes changed unexpectedly: %+v", k1Convs)
		}
	})

	t.Run("summary request", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)

		u0, a0 := um("MODE:echo <<init>>"), am("init")
		if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" {
			t.Fatalf("init failed: %+v", r0)
		}

		compactTool := strings.Replace(testCompactInitial, "## Next Steps", "## Next Steps\nMODE:tool SEQ <<alpha|{\"n\":1};;alpha|{\"n\":2}>>", 1)
		req1 := `{"stream":true,"tool_choice":"required","messages":[` + u0 + `,` + a0 + `,` + um(compactTool) + `],"tools":` + toolsA + `}`
		r1 := parseReply(t, e.post("k", req1))
		if r1.finish != "tool_calls" || len(r1.calls) != 1 {
			t.Fatalf("summary step 1 expected tool_calls, got %+v", r1)
		}
		parts := []string{u0, a0, um(compactTool), assistantCalls(r1.calls), toolJSON(r1.calls[0].id, "R1")}
		r2 := parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
		if r2.finish != "tool_calls" || len(r2.calls) != 1 {
			t.Fatalf("summary step 2 expected tool_calls, got %+v", r2)
		}

		parts = append(parts, assistantCalls(r2.calls), toolJSON(r2.calls[0].id, "R2"), um("MODE:echo <<after-summary>>"))
		parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
		e.waitLog("EV cancel fake-1")

		if strings.Contains(logs(), "abandoned run ") && strings.Contains(logs(), "committed") {
			t.Errorf("summary request must not commit:\n%s", logs())
		}
		mu.Lock()
		kConvs := append([]conv(nil), sessions["k"]...)
		mu.Unlock()
		if len(kConvs) != 1 || len(kConvs[0].hashes) != 1 {
			t.Errorf("summary request must leave stored conv at initial length 1, got %+v", kConvs)
		}
	})

	t.Run("prefix mismatch", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)

		u0, a0 := um("MODE:echo <<init>>"), am("init")
		if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" {
			t.Fatalf("init failed: %+v", r0)
		}
		parts, waiting := runToolLoop(t, e, "k", u0+","+a0, seqPromptMsg(2), 2, toolsA)
		// Mutate u0 in the interrupting request so messages[:k] does not start with stale's prefix.
		parts[0] = um("EDITED")
		parts = append(parts, toolJSON(waiting[0].id, "R2"), um("MODE:echo <<after-mismatch>>"))
		parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
		e.waitLog("EV cancel fake-1")

		if strings.Contains(logs(), "abandoned run ") && strings.Contains(logs(), "committed") {
			t.Errorf("prefix mismatch must not commit:\n%s", logs())
		}
		if ns := e.in("session/new"); len(ns) != 2 {
			t.Errorf("prefix mismatch should open a new session, got %d", len(ns))
		}
		mu.Lock()
		kConvs := append([]conv(nil), sessions["k"]...)
		mu.Unlock()
		if len(kConvs) != 1 || len(kConvs[0].hashes) != 1 {
			t.Errorf("prefix mismatch must not overwrite stored conv: %+v", kConvs)
		}
	})

	t.Run("tool result prefix mismatch", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)

		u0, a0 := um("MODE:echo <<init>>"), am("init")
		if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" {
			t.Fatalf("init failed: %+v", r0)
		}
		parts, waiting := runToolLoop(t, e, "k", u0+","+a0, seqPromptMsg(2), 2, toolsA)
		// Mutate R1 (index 4) delivered earlier in this same turn.
		parts[4] = toolJSON(toStr(get(mustParse(t, parts[4]), "tool_call_id")), "R1-TAMPERED")
		parts = append(parts, toolJSON(waiting[0].id, "R2"), um("MODE:echo <<after-tamper>>"))
		parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
		e.waitLog("EV cancel fake-1")

		if strings.Contains(logs(), "abandoned run ") && strings.Contains(logs(), "committed") {
			t.Errorf("tool result mismatch must not commit:\n%s", logs())
		}
		mu.Lock()
		kConvs := append([]conv(nil), sessions["k"]...)
		mu.Unlock()
		if len(kConvs) != 1 || len(kConvs[0].hashes) != 1 {
			t.Errorf("tool result mismatch must not overwrite stored conv: %+v", kConvs)
		}
	})

	t.Run("missing live assistant message", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)

		u0, a0 := um("MODE:echo <<init>>"), am("init")
		if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" {
			t.Fatalf("init failed: %+v", r0)
		}
		parts, waiting := runToolLoop(t, e, "k", u0+","+a0, seqPromptMsg(2), 2, toolsA)
		// Drop the assistant tool_calls message that issued waiting[0].id.
		parts = append(parts[:len(parts)-1], toolJSON(waiting[0].id, "R2"), um("MODE:echo <<no-assistant>>"))
		parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
		e.waitLog("EV cancel fake-1")

		if strings.Contains(logs(), "abandoned run ") && strings.Contains(logs(), "committed") {
			t.Errorf("missing assistant message must not commit:\n%s", logs())
		}
		mu.Lock()
		kConvs := append([]conv(nil), sessions["k"]...)
		mu.Unlock()
		if len(kConvs) != 1 || len(kConvs[0].hashes) != 1 {
			t.Errorf("missing assistant message must not overwrite stored conv: %+v", kConvs)
		}
	})

	t.Run("priming", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)

		u0, a0 := um("MODE:echo <<init>>"), am("init")
		if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" {
			t.Fatalf("init failed: %+v", r0)
		}
		u1 := um(`MODE:tool <<alpha|{"n":1}>>`)
		r1 := parseReply(t, e.post("k", body("["+u0+","+a0+","+u1+"]", toolsA)))
		if r1.finish != "tool_calls" || len(r1.calls) != 1 {
			t.Fatalf("expected tool_calls, got %+v", r1)
		}
		mu.Lock()
		stale := runsByCall[r1.calls[0].id]
		if stale == nil {
			mu.Unlock()
			t.Fatal("expected parked run in runsByCall")
		}
		stale.priming = 1
		mu.Unlock()

		u2 := um("MODE:echo <<after-priming>>")
		parseReply(t, e.post("k", body("["+u0+","+a0+","+u1+","+assistantCalls(r1.calls)+","+toolJSON(r1.calls[0].id, "R1")+","+u2+"]", toolsA)))
		e.waitLog("EV cancel fake-1")

		if strings.Contains(logs(), "abandoned run ") && strings.Contains(logs(), "committed") {
			t.Errorf("priming run must not commit:\n%s", logs())
		}
		mu.Lock()
		kConvs := append([]conv(nil), sessions["k"]...)
		mu.Unlock()
		if len(kConvs) != 1 || len(kConvs[0].hashes) != 1 {
			t.Errorf("priming run must not overwrite stored conv: %+v", kConvs)
		}
	})
}

func TestACPAbandonedRunCommitsFirstWaitingCallOnBrandNewSession(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)

	// Brand-new session: first tool call of the turn is waiting (no tool results delivered yet).
	u0, a0 := um("prior user"), am("prior assistant")
	u1 := um(`MODE:tool <<alpha|{"n":1}>>`)
	r1 := parseReply(t, e.post("k", body("["+u0+","+a0+","+u1+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 1 {
		t.Fatalf("expected 1st waiting tool_call, got %+v", r1)
	}

	// 1st interruption while the first call is waiting: resumes fake-1 with only R1 + u2.
	u2 := um(`MODE:tool <<alpha|{"n":2}>>`)
	parts := []string{u0, a0, u1, assistantCalls(r1.calls), toolJSON(r1.calls[0].id, "R1"), u2}
	r2 := parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
	e.waitLog("EV cancel fake-1")
	if r2.finish != "tool_calls" || len(r2.calls) != 1 {
		t.Fatalf("after 1st interruption expected tool_calls, got %+v\nlogs:\n%s", r2, logs())
	}
	if ns := e.in("session/new"); len(ns) != 1 {
		t.Fatalf("1st interruption created a new session: %d\nlogs:\n%s", len(ns), logs())
	}
	if strings.Contains(logs(), "history_shorter") {
		t.Fatalf("unexpected history_shorter:\n%s", logs())
	}

	// 2nd interruption while the next first call is waiting: still resumes fake-1.
	u3 := um("MODE:echo <<done>>")
	parts = append(parts, assistantCalls(r2.calls), toolJSON(r2.calls[0].id, "R2"), u3)
	r3 := parseReply(t, e.post("k", body("["+strings.Join(parts, ",")+"]", toolsA)))
	if r3.finish != "stop" || r3.text != "done" {
		t.Fatalf("after 2nd interruption = %+v\nlogs:\n%s", r3, logs())
	}
	if ns := e.in("session/new"); len(ns) != 1 {
		t.Fatalf("2nd interruption created a new session: %d\nlogs:\n%s", len(ns), logs())
	}

	prompts := e.in("session/prompt")
	if len(prompts) != 3 {
		t.Fatalf("expected 3 session/prompt calls, got %d: %q", len(prompts), promptTexts(e))
	}
	for i, p := range prompts {
		if sid := toStr(get(p, "sessionId")); sid != "fake-1" {
			t.Errorf("prompt %d sessionId = %q, want fake-1", i, sid)
		}
	}
	pts := promptTexts(e)
	if !strings.Contains(pts[1], "R1") || !strings.Contains(pts[1], `{"n":2}`) ||
		strings.Contains(pts[1], "prior user") || strings.Contains(pts[1], `{"n":1}`) {
		t.Errorf("prompt after 1st interruption sent wrong delta: %q", pts[1])
	}
	if !strings.Contains(pts[2], "R2") || !strings.Contains(pts[2], "done") ||
		strings.Contains(pts[2], "prior user") || strings.Contains(pts[2], "R1") || strings.Contains(pts[2], `{"n":2}`) {
		t.Errorf("prompt after 2nd interruption sent wrong delta: %q", pts[2])
	}
}
