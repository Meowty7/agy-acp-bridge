package main

import (
	"strings"
	"testing"
)

func TestACPResumeMixedToolResultsAndNotices(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
	u := um(`MODE:tool <<alpha|{"x":1};;alpha|{"x":2}>>`)
	first := parseReply(t, e.post("mixed", body("["+u+"]", toolsA)))
	if len(first.calls) != 2 {
		t.Fatalf("expected two calls: %+v", first)
	}
	a, b := first.calls[0], first.calls[1]
	notices := []string{"<system-update>NOTICE-1</system-update>", "<shell id=\"s\">NOTICE-2</shell>", "<subagent sessionID=\"s\">NOTICE-3</subagent>"}
	history := []string{u, assistantCalls(first.calls), um(notices[0]), toolJSON(b.id, "VALUE-B"), um(notices[1]), toolJSON(a.id, "VALUE-A"), um(notices[2])}
	answer := parseReply(t, e.post("mixed", body("["+strings.Join(history, ",")+"]", toolsA)))
	if answer.finish != "stop" || !strings.Contains(answer.text, "VALUE-A") || !strings.Contains(answer.text, "VALUE-B") {
		t.Fatalf("missing result or resumed turn: %+v", answer)
	}
	last := -1
	for _, notice := range notices {
		i := strings.Index(answer.text, notice)
		if i <= last || strings.Count(answer.text, notice) != 1 {
			t.Errorf("notice missing, duplicated or out of order: %q", answer.text)
		}
		last = i
	}
	if len(e.in("session/new")) != 1 || len(e.in("session/prompt")) != 1 {
		t.Fatal("expected the live run to resume")
	}
}

func TestResumeMixedSuffixStopsAtBoundaryAndSelectsLatestRun(t *testing.T) {
	for _, role := range []string{"user", "system", "developer"} {
		t.Run(role, func(t *testing.T) {
			old, _ := newTestRun()
			latest, _ := newTestRun()
			pOld := &parked{id: "boundary-old", rpcID: 1, reply: make(chan obj, 1), sent: true}
			pLatest := &parked{id: "boundary-new", rpcID: 2, reply: make(chan obj, 1), sent: true}
			mu.Lock()
			old.sink, latest.sink = nil, nil
			old.awaiting, latest.awaiting = []*parked{pOld}, []*parked{pLatest}
			runsByCall[pOld.id], runsByCall[pLatest.id] = old, latest
			mu.Unlock()
			defer func() {
				mu.Lock()
				old.kill("")
				latest.kill("")
				mu.Unlock()
			}()
			msgs := []any{toolMsg(pOld.id, "before"), obj{{"role", role}, {"content", "boundary"}}, toolMsg(pOld.id, "older"), obj{{"role", "user"}, {"content", "<system-update>notice</system-update>"}}, toolMsg(pLatest.id, "latest")}
			dispatchChat(obj{}, msgs, "m", "", true, newSink(true, "next", 1, "m"))
			if got := reply(pLatest); !strings.Contains(got, "latest") {
				t.Fatalf("latest run not selected: %s", got)
			}
			select {
			case got := <-pOld.reply:
				t.Fatalf("older run was resumed: %v", got)
			default:
			}
		})
	}
}

func TestACPResumeMixedSuffixDoesNotCrossBoundary(t *testing.T) {
	for _, role := range []string{"user", "system", "developer"} {
		t.Run(role, func(t *testing.T) {
			e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
			u := um(`MODE:tool <<alpha|{"x":1};;alpha|{"x":2}>>`)
			first := parseReply(t, e.post("boundary", body("["+u+"]", toolsA)))
			if len(first.calls) != 2 {
				t.Fatalf("expected two calls: %+v", first)
			}
			history := []string{u, assistantCalls(first.calls), toolJSON(first.calls[0].id, "BEFORE-BOUNDARY"), stringify(obj{{"role", role}, {"content", "boundary"}}), um("<system-update>notice</system-update>"), toolJSON(first.calls[1].id, "AFTER-BOUNDARY")}
			answer := parseReply(t, e.post("boundary", body("["+strings.Join(history, ",")+"]", toolsA)))
			if answer.finish != "stop" || !strings.Contains(answer.text, "AFTER-BOUNDARY") || strings.Contains(answer.text, "BEFORE-BOUNDARY") {
				t.Fatalf("crossed %s boundary: %+v", role, answer)
			}
		})
	}
}
