package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestACPOverlappingCancelDelayDoesNotFailBusy(t *testing.T) {
	savedBusy := acpBusyTimeout
	acpBusyTimeout = 120 * time.Millisecond
	t.Cleanup(func() { acpBusyTimeout = savedBusy })

	logs := captureLog(t)
	e := startACP(t, "FAKE_CANCEL_DELAY_MS", "400")

	u0, a0 := um("MODE:echo <<init>>"), am("init")
	if r0 := parseReply(t, e.post("k", body("["+u0+"]", ""))); r0.text != "init" || r0.finish != "stop" {
		t.Fatalf("init failed: %+v", r0)
	}

	reqA := make(chan string, 1)
	go func() { reqA <- e.post("k", body("["+u0+","+a0+","+um("MODE:hang")+"]", "")) }()
	e.waitLog("MODE:hang")

	rB := parseReply(t, e.post("k", body("["+u0+","+a0+","+um("MODE:echo <<taken-over>>")+"]", "")))
	if rB.finish != "stop" || rB.text != "taken-over" {
		t.Fatalf("request B failed: %+v\nlogs:\n%s", rB, logs())
	}
	replyA := parseReply(t, <-reqA)
	if !strings.Contains(replyA.text, "replaced by a newer request") || replyA.finish != "stop" {
		t.Fatalf("request A reply = %+v", replyA)
	}
	if n := len(e.in("session/cancel")); n != 1 {
		t.Fatalf("expected 1 session/cancel, got %d", n)
	}
	if n := len(e.in("session/new")); n != 1 {
		t.Fatalf("expected 1 session/new, got %d\nlogs:\n%s", n, logs())
	}
}

func TestACPOverlappingTripleTakeoverLatestWinsNoBackwardsCommit(t *testing.T) {
	for _, tc := range []struct {
		name string
		lean string
		mode string // "extended" or "replaced"
	}{
		{name: "standard_extended", lean: "0", mode: "extended"},
		{name: "standard_replaced", lean: "0", mode: "replaced"},
		{name: "lean_extended", lean: "1", mode: "extended"},
		{name: "lean_replaced", lean: "1", mode: "replaced"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			savedBusy := acpBusyTimeout
			acpBusyTimeout = 150 * time.Millisecond
			t.Cleanup(func() { acpBusyTimeout = savedBusy })

			logs := captureLog(t)
			e := startACP(t, "AGY_PROXY_ACP_LEAN", tc.lean, "FAKE_CANCEL_DELAY_MS", "450")

			u0, a0 := um("MODE:echo <<init>>"), am("init")
			if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" {
				t.Fatalf("init failed: %+v", r0)
			}

			parts, waiting := runToolLoop(t, e, "k", u0+","+a0, seqPromptMsg(2), 2, toolsA)
			base := append([]string{}, parts...)
			base = append(base, toolJSON(waiting[0].id, "R2"))

			uB := um("B-stale")
			uC := um("MODE:echo <<C-latest>>")

			chB := make(chan string, 1)
			go func() {
				chB <- e.post("k", body("["+strings.Join(append(append([]string{}, base...), uB), ",")+"]", toolsA))
			}()
			e.waitLog("EV cancel fake-1")

			msgsC := append([]string{}, base...)
			if tc.mode == "extended" {
				msgsC = append(msgsC, uB, uC)
			} else {
				msgsC = append(msgsC, uC)
			}
			chC := make(chan string, 1)
			go func() {
				chC <- e.post("k", body("["+strings.Join(msgsC, ",")+"]", toolsA))
			}()

			replyC := parseReply(t, <-chC)
			if replyC.finish != "stop" || replyC.text != "C-latest" {
				t.Fatalf("request C failed: %+v\nlogs:\n%s", replyC, logs())
			}
			replyB := parseReply(t, <-chB)
			if !strings.Contains(replyB.text, "replaced by a newer request") || replyB.finish != "stop" {
				t.Fatalf("request B should be replaced, got %+v\nlogs:\n%s", replyB, logs())
			}

			if n := len(e.in("session/cancel")); n != 1 {
				t.Fatalf("expected 1 session/cancel, got %d\nlogs:\n%s", n, logs())
			}
			if n := len(e.in("session/new")); n != 1 {
				t.Fatalf("expected 1 session/new, got %d\nlogs:\n%s", n, logs())
			}

			// Request D extends C's reply and must resume fake-1 cleanly without history_edited.
			msgsD := append(append([]string{}, msgsC...), am("C-latest"), um("MODE:echo <<D-next>>"))
			replyD := parseReply(t, e.post("k", body("["+strings.Join(msgsD, ",")+"]", toolsA)))
			if replyD.finish != "stop" || replyD.text != "D-next" {
				t.Fatalf("request D failed: %+v\nlogs:\n%s", replyD, logs())
			}
			if n := len(e.in("session/new")); n != 1 {
				t.Fatalf("request D opened a new session (%d)\nlogs:\n%s", n, logs())
			}
			if strings.Contains(logs(), "history_edited") || strings.Contains(logs(), "still busy") {
				t.Fatalf("unexpected history_edited/busy in logs:\n%s", logs())
			}
			pts := promptTexts(e)
			lastPrompt := pts[len(pts)-1]
			if !strings.Contains(lastPrompt, "D-next") || strings.Contains(lastPrompt, "C-latest") || strings.Contains(lastPrompt, "B-stale") {
				t.Fatalf("request D sent wrong delta: %q", lastPrompt)
			}
		})
	}
}

func TestACPOverlappingBrandNewSessionAndOpenFailureDoesNotDropConv(t *testing.T) {
	t.Run("brand_new_session_overlap", func(t *testing.T) {
		savedBusy := acpBusyTimeout
		acpBusyTimeout = 120 * time.Millisecond
		t.Cleanup(func() { acpBusyTimeout = savedBusy })

		logs := captureLog(t)
		e := startACP(t, "FAKE_CANCEL_DELAY_MS", "300")

		chA := make(chan string, 1)
		go func() { chA <- e.post("k-new", body("["+um("MODE:hang")+"]", "")) }()
		e.waitLog("MODE:hang")

		replyB := parseReply(t, e.post("k-new", body("["+um("MODE:echo <<B-wins>>")+"]", "")))
		if replyB.finish != "stop" || replyB.text != "B-wins" {
			t.Fatalf("request B failed: %+v\nlogs:\n%s", replyB, logs())
		}
		replyA := parseReply(t, <-chA)
		if !strings.Contains(replyA.text, "replaced by a newer request") || replyA.finish != "stop" {
			t.Fatalf("request A reply = %+v", replyA)
		}
	})

	t.Run("stopped_reopen_failure_does_not_drop_conv", func(t *testing.T) {
		logs := captureLog(t)
		gate := filepath.Join(t.TempDir(), "release")
		e := startACP(t, "FAKE_REOPEN_GATE", gate, "FAKE_SET_MODEL_FAIL_FOR", "gemini-4-neon-medium")

		u0, a0 := um("MODE:echo <<init>>"), am("init")
		if r0 := parseReply(t, postModel(e, "k", "gemini-4-neon-high", "["+u0+"]", toolsA)); r0.text != "init" {
			t.Fatalf("init failed: %+v", r0)
		}
		// Kill child so the next request must reopen fake-1.
		postModel(e, "k", "gemini-4-neon-high", "["+u0+","+a0+","+um("MODE:die")+"]", toolsA)
		e.post("warm", body("["+um("warmup")+"]", ""))

		chA := make(chan string, 1)
		go func() {
			chA <- postModel(e, "k", "gemini-4-neon-medium", "["+u0+","+a0+","+um("MODE:echo <<A>>")+"]", toolsA)
		}()
		e.waitLog("EV resume held")

		chB := make(chan string, 1)
		go func() {
			chB <- postModel(e, "k", "gemini-4-neon-high", "["+u0+","+a0+","+um("MODE:echo <<B-ok>>")+"]", toolsA)
		}()
		time.Sleep(150 * time.Millisecond)
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}

		replyB := parseReply(t, <-chB)
		if replyB.finish != "stop" || replyB.text != "B-ok" {
			t.Fatalf("request B failed: %+v\nlogs:\n%s", replyB, logs())
		}
		replyA := parseReply(t, <-chA)
		if !strings.Contains(replyA.text, "replaced by a newer request") || replyA.finish != "stop" {
			t.Fatalf("request A reply = %+v", replyA)
		}
		if n := len(e.in("session/new")); n != 2 { // 1 for k (fake-1), 1 for warm (fake-2)
			t.Fatalf("expected 2 session/new (k + warm, no re-prime), got %d\nlogs:\n%s", n, logs())
		}
	})
}

func TestACPOverlappingSummaryAndNormalTakeover(t *testing.T) {
	compactWithEcho := strings.Replace(testCompactInitial, "## Next Steps", "## Next Steps\nMODE:echo <<summary-body>>", 1)

	t.Run("parked_turn_waiting_summary_runs_after_takeover", func(t *testing.T) {
		savedBusy := acpBusyTimeout
		acpBusyTimeout = 120 * time.Millisecond
		t.Cleanup(func() { acpBusyTimeout = savedBusy })

		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_CANCEL_DELAY_MS", "350")

		u0, a0 := um("MODE:echo <<init>>"), am("init")
		if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" {
			t.Fatalf("init failed: %+v", r0)
		}

		parts, waiting := runToolLoop(t, e, "k", u0+","+a0, seqPromptMsg(2), 2, toolsA)

		sumCh := make(chan string, 1)
		go func() {
			sumCh <- e.post("k", body("["+u0+","+a0+","+um(compactWithEcho)+"]", toolsA))
		}()
		waitFor(t, "summary request waiting on busy session", func() bool {
			s := acpSess["fake-1"]
			return s != nil && s.users == 2
		})

		uB := um("MODE:echo <<B-ok>>")
		msgsB := append(append([]string{}, parts...), toolJSON(waiting[0].id, "R2"), uB)
		replyB := parseReply(t, e.post("k", body("["+strings.Join(msgsB, ",")+"]", toolsA)))
		if replyB.finish != "stop" || replyB.text != "B-ok" {
			t.Fatalf("request B failed: %+v\nlogs:\n%s", replyB, logs())
		}
		replySum := parseReply(t, <-sumCh)
		if replySum.finish != "stop" || replySum.text != "summary-body" {
			t.Fatalf("waiting summary should be answered after B, got %+v\nlogs:\n%s", replySum, logs())
		}
		if n := len(e.in("session/cancel")); n != 1 {
			t.Fatalf("expected 1 session/cancel, got %d", n)
		}

		msgsC := append(append([]string{}, msgsB...), am("B-ok"), um("MODE:echo <<C-ok>>"))
		replyC := parseReply(t, e.post("k", body("["+strings.Join(msgsC, ",")+"]", toolsA)))
		if replyC.finish != "stop" || replyC.text != "C-ok" {
			t.Fatalf("request C failed: %+v\nlogs:\n%s", replyC, logs())
		}
		if n := len(e.in("session/new")); n != 1 {
			t.Fatalf("expected 1 session/new, got %d\nlogs:\n%s", n, logs())
		}
		if !strings.Contains(logs(), "summary request answered on conv fake-1, not committed\n") {
			t.Fatalf("expected summary not committed log in:\n%s", logs())
		}
		if strings.Contains(logs(), "history_edited") || strings.Contains(logs(), "still busy") {
			t.Fatalf("unexpected history_edited/busy in logs:\n%s", logs())
		}
	})

	t.Run("running_turn_waiting_summary_runs_after_takeover", func(t *testing.T) {
		savedBusy := acpBusyTimeout
		acpBusyTimeout = 120 * time.Millisecond
		t.Cleanup(func() { acpBusyTimeout = savedBusy })

		logs := captureLog(t)
		e := startACP(t, "FAKE_CANCEL_DELAY_MS", "350")

		u0, a0 := um("MODE:echo <<init>>"), am("init")
		if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" {
			t.Fatalf("init failed: %+v", r0)
		}

		chA := make(chan string, 1)
		go func() {
			chA <- e.post("k", body("["+u0+","+a0+","+um("MODE:hang")+"]", toolsA))
		}()
		e.waitLog("MODE:hang")

		sumCh := make(chan string, 1)
		go func() {
			sumCh <- e.post("k", body("["+u0+","+a0+","+um(compactWithEcho)+"]", toolsA))
		}()
		waitFor(t, "summary request waiting on running turn", func() bool {
			s := acpSess["fake-1"]
			return s != nil && s.users == 2
		})

		uB := um("MODE:echo <<B-ok>>")
		replyB := parseReply(t, e.post("k", body("["+u0+","+a0+","+uB+"]", toolsA)))
		if replyB.finish != "stop" || replyB.text != "B-ok" {
			t.Fatalf("request B failed: %+v\nlogs:\n%s", replyB, logs())
		}
		replyA := parseReply(t, <-chA)
		if !strings.Contains(replyA.text, "replaced by a newer request") || replyA.finish != "stop" {
			t.Fatalf("request A should be replaced, got %+v", replyA)
		}
		replySum := parseReply(t, <-sumCh)
		if replySum.finish != "stop" || replySum.text != "summary-body" {
			t.Fatalf("waiting summary should be answered after B, got %+v\nlogs:\n%s", replySum, logs())
		}
		if n := len(e.in("session/cancel")); n != 1 {
			t.Fatalf("expected 1 session/cancel, got %d\nlogs:\n%s", n, logs())
		}

		replyC := parseReply(t, e.post("k", body("["+u0+","+a0+","+uB+","+am("B-ok")+","+um("MODE:echo <<C-ok>>")+"]", toolsA)))
		if replyC.finish != "stop" || replyC.text != "C-ok" {
			t.Fatalf("request C failed: %+v\nlogs:\n%s", replyC, logs())
		}
		if n := len(e.in("session/new")); n != 1 {
			t.Fatalf("expected 1 session/new, got %d\nlogs:\n%s", n, logs())
		}
		pts := promptTexts(e)
		if len(pts) != 5 {
			t.Fatalf("expected 5 prompts (init, hang, B, summary, C), got %d: %q", len(pts), pts)
		}
		if !strings.Contains(pts[2], "B-ok") || !strings.Contains(pts[3], "summary-body") || !strings.Contains(pts[4], "C-ok") || strings.Contains(pts[4], "B-ok") {
			t.Fatalf("unexpected prompt order/deltas: %q", pts)
		}
		if !strings.Contains(logs(), "summary request answered on conv fake-1, not committed\n") {
			t.Fatalf("expected summary not committed log in:\n%s", logs())
		}
	})

	t.Run("active_summary_holding_session_still_replaced_by_newer_request", func(t *testing.T) {
		savedBusy := acpBusyTimeout
		acpBusyTimeout = 120 * time.Millisecond
		t.Cleanup(func() { acpBusyTimeout = savedBusy })

		logs := captureLog(t)
		e := startACP(t, "FAKE_CANCEL_DELAY_MS", "300")

		u0, a0 := um("MODE:echo <<init>>"), am("init")
		if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" {
			t.Fatalf("init failed: %+v", r0)
		}

		compactHang := strings.Replace(testCompactInitial, "## Next Steps", "## Next Steps\nMODE:hang", 1)
		sumCh := make(chan string, 1)
		go func() {
			sumCh <- e.post("k", body("["+u0+","+a0+","+um(compactHang)+"]", toolsA))
		}()
		e.waitLog("MODE:hang")

		replyB := parseReply(t, e.post("k", body("["+u0+","+a0+","+um("MODE:echo <<B-wins>>")+"]", toolsA)))
		if replyB.finish != "stop" || replyB.text != "B-wins" {
			t.Fatalf("request B failed: %+v\nlogs:\n%s", replyB, logs())
		}
		replySum := parseReply(t, <-sumCh)
		if !strings.Contains(replySum.text, "replaced by a newer request") || replySum.finish != "stop" {
			t.Fatalf("active summary holding sess.turn should be replaced, got %+v\nlogs:\n%s", replySum, logs())
		}
		if n := len(e.in("session/cancel")); n != 1 {
			t.Fatalf("expected 1 session/cancel, got %d", n)
		}
	})
}

func TestACPNeverReturnsFromCancelTimesOut(t *testing.T) {
	savedCompact := acpCompactTimeout
	acpCompactTimeout = 180 * time.Millisecond
	t.Cleanup(func() { acpCompactTimeout = savedCompact })

	_ = captureLog(t)
	e := startACP(t, "FAKE_CANCEL_DELAY_MS", "1200")

	u0, a0 := um("MODE:echo <<init>>"), am("init")
	if r0 := parseReply(t, e.post("k", body("["+u0+"]", ""))); r0.text != "init" || r0.finish != "stop" {
		t.Fatalf("init failed: %+v", r0)
	}

	chA := make(chan string, 1)
	go func() { chA <- e.post("k", body("["+u0+","+a0+","+um("MODE:hang")+"]", "")) }()
	e.waitLog("MODE:hang")

	replyB := parseReply(t, e.post("k", body("["+u0+","+a0+","+um("MODE:echo <<never>>")+"]", "")))
	if !strings.Contains(replyB.text, "the session is still busy with an earlier turn") {
		t.Fatalf("expected busy timeout error, got %+v", replyB)
	}
	<-chA
}

func TestACPOverlappingCancelInFlightTakeoverChain(t *testing.T) {
	savedBusy := acpBusyTimeout
	acpBusyTimeout = 120 * time.Millisecond
	t.Cleanup(func() { acpBusyTimeout = savedBusy })

	logs := captureLog(t)
	e := startACP(t, "FAKE_CANCEL_DELAY_MS", "400")

	u0, a0 := um("MODE:echo <<init>>"), am("init")
	if r0 := parseReply(t, e.post("k", body("["+u0+"]", ""))); r0.text != "init" || r0.finish != "stop" {
		t.Fatalf("init failed: %+v", r0)
	}

	// B starts running session/prompt in fake-1 and hangs until cancelled.
	chB := make(chan string, 1)
	go func() { chB <- e.post("k", body("["+u0+","+a0+","+um("MODE:hang")+"]", "")) }()
	e.waitLog("MODE:hang")

	// C arrives, cancels B once, and waits on fake-1 while B sleeps in FAKE_CANCEL_DELAY_MS.
	chC := make(chan string, 1)
	go func() { chC <- e.post("k", body("["+u0+","+a0+","+um("MODE:echo <<C-stale>>")+"]", "")) }()
	e.waitLog("EV cancel fake-1")

	// D arrives while B is still cancelling and C is waiting; D takes over without a 2nd cancel.
	replyD := parseReply(t, e.post("k", body("["+u0+","+a0+","+um("MODE:echo <<D-wins>>")+"]", "")))
	if replyD.finish != "stop" || replyD.text != "D-wins" {
		t.Fatalf("request D failed: %+v\nlogs:\n%s", replyD, logs())
	}
	for name, ch := range map[string]chan string{"B": chB, "C": chC} {
		rep := parseReply(t, <-ch)
		if !strings.Contains(rep.text, "replaced by a newer request") || rep.finish != "stop" {
			t.Fatalf("request %s should be replaced, got %+v\nlogs:\n%s", name, rep, logs())
		}
	}
	if n := len(e.in("session/cancel")); n != 1 {
		t.Fatalf("expected 1 session/cancel, got %d\nlogs:\n%s", n, logs())
	}

	// E extends D and resumes fake-1 sending only uE.
	replyE := parseReply(t, e.post("k", body("["+u0+","+a0+","+um("MODE:echo <<D-wins>>")+","+am("D-wins")+","+um("MODE:echo <<E-next>>")+"]", "")))
	if replyE.finish != "stop" || replyE.text != "E-next" {
		t.Fatalf("request E failed: %+v\nlogs:\n%s", replyE, logs())
	}
	if n := len(e.in("session/new")); n != 1 {
		t.Fatalf("expected 1 session/new, got %d\nlogs:\n%s", n, logs())
	}
	pts := promptTexts(e)
	if last := pts[len(pts)-1]; !strings.Contains(last, "E-next") || strings.Contains(last, "D-wins") {
		t.Fatalf("request E sent wrong delta: %q", last)
	}
	if strings.Contains(logs(), "history_edited") || strings.Contains(logs(), "still busy") {
		t.Fatalf("unexpected history_edited/busy in logs:\n%s", logs())
	}
}

func TestCommitConvNeverMovesBackwards(t *testing.T) {
	mu.Lock()
	sessions, sessionOrder = map[string][]conv{}, nil
	clearSysCache()
	m0, m1, m2, m3 := mustParse(t, um("0")), mustParse(t, am("1")), mustParse(t, um("2")), mustParse(t, am("3"))
	commitConv("k", "conv-1", "m", []any{m0, m1, m2, m3}, "sys1")
	commitConv("k", "conv-1", "m", []any{m0, m1}, "sys0")
	got := append([]conv(nil), sessions["k"]...)
	mu.Unlock()
	if len(got) != 1 || len(got[0].hashes) != 4 {
		t.Fatalf("session memory moved backwards: %+v", got)
	}
}
