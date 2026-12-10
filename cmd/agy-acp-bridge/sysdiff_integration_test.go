package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func sysPromptSample() string {
	var lines []string
	lines = append(lines, "# Core Rules")
	lines = append(lines, "UNIQUE_BODY_TOKEN_ALPHA_918273")
	for i := 1; i <= 20; i++ {
		lines = append(lines, fmt.Sprintf("Baseline instruction line %02d for testing diff size threshold.", i))
	}
	lines = append(lines, "## Algo")
	lines = append(lines, "Step one under algo section.")
	lines = append(lines, "Step two under algo section.")
	lines = append(lines, "Step three under algo section.")
	lines = append(lines, "## Tail")
	lines = append(lines, "Final baseline instruction.")
	return strings.Join(lines, "\n")
}

func sysMsg(content string) string {
	return stringify(obj{{"role", "system"}, {"content", content}})
}

func TestACPSystemPromptDiffAddRemoveAndLog(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")

	baseSys := sysPromptSample()
	addedLine := "MEMORY REMINDER: UNIQUE_ADDED_TOKEN_445566"
	sysWithExtra := baseSys + "\n" + addedLine

	u1 := um("MODE:echo <<one>>")
	a1 := am("one")
	u2 := um("MODE:echo <<two>>")
	a2 := am("two")
	u3 := um("MODE:echo <<three>>")
	a3 := am("three")
	u4 := um("MODE:echo <<four>>")

	// Turn 1: establishes baseSys
	e.post("k-diff", body("["+sysMsg(baseSys)+","+u1+"]", toolsA))

	// Turn 2 (a): add one line at the end
	e.post("k-diff", body("["+sysMsg(sysWithExtra)+","+u1+","+a1+","+u2+"]", toolsA))
	prompts := promptTexts(e)
	if len(prompts) != 2 {
		t.Fatalf("expected 2 prompts, got %d", len(prompts))
	}
	p2 := prompts[1]
	if !strings.Contains(p2, "System (changes to the earlier instructions; everything else is unchanged):") {
		t.Errorf("turn 2 missing diff header: %q", p2)
	}
	if !strings.Contains(p2, "Added:\n") || !strings.Contains(p2, addedLine) {
		t.Errorf("turn 2 missing Added section or added line: %q", p2)
	}
	if strings.Contains(p2, "Removed:") {
		t.Errorf("turn 2 should omit empty Removed section: %q", p2)
	}
	if strings.Contains(p2, "UNIQUE_BODY_TOKEN_ALPHA_918273") {
		t.Errorf("turn 2 leaked unchanged system body: %q", p2)
	}
	if !strings.Contains(p2, "The latest user message replaces any earlier plan, style or format in this conversation. Follow it.\n\n") {
		t.Errorf("turn 2 missing latest-user-message line: %q", p2)
	}

	// Turn 3 (b): remove the added line
	e.post("k-diff", body("["+sysMsg(baseSys)+","+u1+","+a1+","+u2+","+a2+","+u3+"]", toolsA))
	prompts = promptTexts(e)
	if len(prompts) != 3 {
		t.Fatalf("expected 3 prompts, got %d", len(prompts))
	}
	p3 := prompts[2]
	if !strings.Contains(p3, "System (changes to the earlier instructions; everything else is unchanged):") {
		t.Errorf("turn 3 missing diff header: %q", p3)
	}
	if !strings.Contains(p3, "Removed:\n") || !strings.Contains(p3, addedLine) {
		t.Errorf("turn 3 missing Removed section or removed line: %q", p3)
	}
	if strings.Contains(p3, "Added:") {
		t.Errorf("turn 3 should omit empty Added section: %q", p3)
	}
	if strings.Contains(p3, "UNIQUE_BODY_TOKEN_ALPHA_918273") {
		t.Errorf("turn 3 leaked unchanged system body: %q", p3)
	}

	// Turn 4 (f): unchanged system prompt
	e.post("k-diff", body("["+sysMsg(baseSys)+","+u1+","+a1+","+u2+","+a2+","+u3+","+a3+","+u4+"]", toolsA))
	prompts = promptTexts(e)
	if len(prompts) != 4 {
		t.Fatalf("expected 4 prompts, got %d", len(prompts))
	}
	p4 := prompts[3]
	if strings.Contains(p4, "System (changes") || strings.Contains(p4, "System (updated") {
		t.Errorf("turn 4 should not send any system section when unchanged: %q", p4)
	}

	// (g) Log checks: sent diff present, no system content leaked
	allLogs := logs()
	if got := strings.Count(allLogs, "system changed: sent diff "); got != 2 {
		t.Errorf("expected 2 sent diff log lines, got %d in:\n%s", got, allLogs)
	}
	if strings.Contains(allLogs, "UNIQUE_BODY_TOKEN_ALPHA_918273") || strings.Contains(allLogs, "UNIQUE_ADDED_TOKEN_445566") {
		t.Errorf("log leaked system prompt content:\n%s", allLogs)
	}
}

func TestACPSystemPromptDiffUnderSectionHeading(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")

	sys1 := sysPromptSample()
	sys2 := strings.Replace(sys1, "Step two under algo section.", "Step two MODIFIED_UNDER_ALGO.", 1)

	u1, a1, u2 := um("MODE:echo <<one>>"), am("one"), um("MODE:echo <<two>>")
	e.post("k-sec", body("["+sysMsg(sys1)+","+u1+"]", toolsA))
	e.post("k-sec", body("["+sysMsg(sys2)+","+u1+","+a1+","+u2+"]", toolsA))

	prompts := promptTexts(e)
	if len(prompts) != 2 {
		t.Fatalf("expected 2 prompts, got %d", len(prompts))
	}
	p2 := prompts[1]
	wantRemoved := "Removed:\n(under \"## Algo\")\nStep two under algo section."
	wantAdded := "Added:\n(under \"## Algo\")\nStep two MODIFIED_UNDER_ALGO."
	if !strings.Contains(p2, wantRemoved) {
		t.Errorf("missing Removed block under heading:\nwant substring: %q\ngot: %q", wantRemoved, p2)
	}
	if !strings.Contains(p2, wantAdded) {
		t.Errorf("missing Added block under heading:\nwant substring: %q\ngot: %q", wantAdded, p2)
	}
	if strings.Contains(p2, "UNIQUE_BODY_TOKEN_ALPHA_918273") {
		t.Errorf("prompt leaked unrelated system body: %q", p2)
	}
	if !strings.Contains(logs(), "system changed: sent diff lines=2 ") {
		t.Errorf("expected sent diff lines=2 in log:\n%s", logs())
	}
}

func TestACPSystemPromptDiffLargeChangeFallsBackToFull(t *testing.T) {
	t.Run("over_30_percent_chars", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
		sys1 := "Line 1\nLine 2\nLine 3\nLine 4"
		sys2 := "Line 1\nCompletely rewritten huge replacement text that exceeds thirty percent of total size\nLine 3\nLine 4"
		u1, a1, u2 := um("MODE:echo <<one>>"), am("one"), um("MODE:echo <<two>>")
		e.post("k-big", body("["+sysMsg(sys1)+","+u1+"]", toolsA))
		e.post("k-big", body("["+sysMsg(sys2)+","+u1+","+a1+","+u2+"]", toolsA))
		p2 := promptTexts(e)[1]
		if !strings.HasPrefix(p2, "System (updated instructions, replace the earlier ones): "+sys2+"\n\n") {
			t.Errorf("expected full updated system prompt, got %q", p2)
		}
		if !strings.Contains(logs(), fmt.Sprintf("system changed: sent full chars=%d reason=large_change", len(sys2))) {
			t.Errorf("expected reason=large_change log, got:\n%s", logs())
		}
	})

	t.Run("over_40_lines_changed", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
		var b1, b2 []string
		// Make total size large enough that 42 short lines are < 30% of chars.
		for i := 0; i < 60; i++ {
			b1 = append(b1, fmt.Sprintf("Long unchanged anchor paragraph number %02d with plenty of padding characters to keep char diff under 30 percent.", i))
			b2 = append(b2, fmt.Sprintf("Long unchanged anchor paragraph number %02d with plenty of padding characters to keep char diff under 30 percent.", i))
		}
		for i := 0; i < 42; i++ {
			b2 = append(b2, fmt.Sprintf("x%d", i))
		}
		sys1 := strings.Join(b1, "\n")
		sys2 := strings.Join(b2, "\n")
		u1, a1, u2 := um("MODE:echo <<one>>"), am("one"), um("MODE:echo <<two>>")
		e.post("k-lines", body("["+sysMsg(sys1)+","+u1+"]", toolsA))
		e.post("k-lines", body("["+sysMsg(sys2)+","+u1+","+a1+","+u2+"]", toolsA))
		p2 := promptTexts(e)[1]
		if !strings.HasPrefix(p2, "System (updated instructions, replace the earlier ones): "+sys2+"\n\n") {
			t.Errorf("expected full updated system prompt when >40 lines changed, got %q", p2)
		}
		if !strings.Contains(logs(), fmt.Sprintf("system changed: sent full chars=%d reason=large_change", len(sys2))) {
			t.Errorf("expected reason=large_change log, got:\n%s", logs())
		}
	})
}

func TestACPSystemPromptDiffUnknownPreviousAfterRestart(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
	path := filepath.Join(t.TempDir(), "sessions.json")
	p := startSessionStore(path)

	sys1 := sysPromptSample()
	sys2 := sys1 + "\nAdded after restart"
	u1, a1, u2 := um("MODE:echo <<one>>"), am("one"), um("MODE:echo <<two>>")

	e.post("k-restart", body("["+sysMsg(sys1)+","+u1+"]", toolsA))
	p.stop()
	acpShutdown()
	mu.Lock()
	sessions, sessionOrder, acpSess, bridges = map[string][]conv{}, nil, map[string]*asess{}, map[string]*asess{}
	mu.Unlock()

	p = startSessionStore(path)
	t.Cleanup(p.stop)

	e.post("k-restart", body("["+sysMsg(sys2)+","+u1+","+a1+","+u2+"]", toolsA))
	prompts := promptTexts(e)
	if len(prompts) != 2 {
		t.Fatalf("expected 2 prompts, got %d", len(prompts))
	}
	if !strings.HasPrefix(prompts[1], "System (updated instructions, replace the earlier ones): "+sys2+"\n\n") {
		t.Errorf("expected full updated system prompt when previous is unknown, got %q", prompts[1])
	}
	if !strings.Contains(logs(), fmt.Sprintf("system changed: sent full chars=%d reason=unknown_previous", len(sys2))) {
		t.Errorf("expected reason=unknown_previous log, got:\n%s", logs())
	}
}

func TestPrintSystemPromptDiff(t *testing.T) {
	logs := captureLog(t)
	stub := useStubAgy(t, "resume-ok")
	mu.Lock()
	sessions, sessionOrder = map[string][]conv{}, nil
	mu.Unlock()
	savedCaveman := caveman
	defer func() { caveman = savedCaveman }()
	caveman = ""
	ts := testServer(t)

	turn := func(msgs string) {
		code, body, _ := do(t, ts, "POST", "/v1/chat/completions", chatBody(false, msgs), "X-Opencode-Session-Id", "k-print")
		if code != 200 {
			t.Fatalf("status %d: %s", code, body)
		}
	}

	sys1 := sysPromptSample()
	added := "MEMORY REMINDER: PRINT_ADDED_778899"
	sys2 := sys1 + "\n" + added
	u1, a1, u2, a2, u3 := um("u1"), am("a1"), um("u2"), am("a2"), um("u3")

	turn("[" + sysMsg(sys1) + "," + u1 + "]")
	turn("[" + sysMsg(sys2) + "," + u1 + "," + a1 + "," + u2 + "]")
	turn("[" + sysMsg(sys1) + "," + u1 + "," + a1 + "," + u2 + "," + a2 + "," + u3 + "]")

	out := stub()
	if !strings.Contains(out, "System (changes to the earlier instructions; everything else is unchanged):") {
		t.Errorf("print backend did not send diff:\n%s", out)
	}
	if !strings.Contains(out, "Added:\\n") || !strings.Contains(out, "Removed:\\n") {
		t.Errorf("print backend missing Added/Removed sections:\n%s", out)
	}
	// UNIQUE_BODY_TOKEN_ALPHA_918273 appears in turn 1 (full), not in turn 2 or 3.
	if got := strings.Count(out, "UNIQUE_BODY_TOKEN_ALPHA_918273"); got != 1 {
		t.Errorf("expected unique body once (only turn 1), got %d:\n%s", got, out)
	}
	allLogs := logs()
	if got := strings.Count(allLogs, "system changed: sent diff "); got != 2 {
		t.Errorf("expected 2 sent diff logs in print mode, got %d:\n%s", got, allLogs)
	}
	if strings.Contains(allLogs, "UNIQUE_BODY_TOKEN_ALPHA_918273") || strings.Contains(allLogs, "PRINT_ADDED_778899") {
		t.Errorf("log leaked system content:\n%s", allLogs)
	}
}
