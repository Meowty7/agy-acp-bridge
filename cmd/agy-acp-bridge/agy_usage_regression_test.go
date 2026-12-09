package main

import (
	"fmt"
	"strings"
	"testing"
)

func checkAgyUsage(t *testing.T, logs string, n int) {
	t.Helper()
	sum := n * (n + 1) / 2
	want := fmt.Sprintf("agy usage %s prompts=%d in=%d cached=%d out=%d thought=%d", defaultModel, n, 100*sum, 50*sum, 10*sum, 3*sum)
	if strings.Count(logs, "agy usage ") != 1 || !strings.Contains(logs, want+"\n") {
		t.Fatalf("want %q exactly once, logs:\n%s", want, logs)
	}
}

func TestAGYUsageSimple(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "FAKE_PROMPT_USAGE", "1")
	e.post("k", body("["+um("hello")+"]", ""))
	checkAgyUsage(t, logs(), 1)
}

func TestAGYUsagePriming(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "FAKE_PROMPT_USAGE", "1")
	promptMaxFor(t, 400)
	text := strings.Repeat("A paragraph of context.\n\n", 100)
	e.post("k", body("["+um(text)+"]", ""))
	n := len(e.in("session/prompt"))
	if n < 3 {
		t.Fatalf("expected multiple priming prompts, got %d", n)
	}
	checkAgyUsage(t, logs(), n)
}

func TestAGYUsageToolResume(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "FAKE_PROMPT_USAGE", "1")
	msg := um("MODE:tool <<alpha|{}>>")
	r := parseReply(t, e.post("k", body("["+msg+"]", toolsA)))
	if len(r.calls) != 1 || strings.Contains(logs(), "agy usage ") {
		t.Fatalf("expected parked tool call and no final usage: %+v\n%s", r, logs())
	}
	r = parseReply(t, e.post("k", body("["+msg+","+assistantCalls(r.calls)+","+toolJSON(r.calls[0].id, "result")+"]", toolsA)))
	if r.text != "[result]" || len(e.in("session/prompt")) != 1 {
		t.Fatalf("tool resume: %+v", r)
	}
	checkAgyUsage(t, logs(), 1)
}

func TestAGYUsageCorrective(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "FAKE_PROMPT_USAGE", "1")
	r := parseReply(t, e.post("k", body("["+um("MODE:silent")+"]", "")))
	if r.text != "switched" || len(e.in("session/prompt")) != 2 {
		t.Fatalf("expected corrective prompt: %+v", r)
	}
	checkAgyUsage(t, logs(), 2)
}

func TestAGYUsageMissing(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	e.post("k", body("["+um("NOUSAGE")+"]", ""))
	if strings.Contains(logs(), "agy usage ") {
		t.Fatalf("unexpected usage log: %s", logs())
	}
}

func TestAGYUsageStoppedRun(t *testing.T) {
	logs := captureLog(t)
	r := &run{acp: true, opts: startOpts{model: defaultModel}, agyPrompts: 1, agyInput: 100, agyCached: 50, agyOutput: 10, agyThought: 3}
	mu.Lock()
	r.kill("test stop")
	mu.Unlock()
	checkAgyUsage(t, logs(), 1)
}
