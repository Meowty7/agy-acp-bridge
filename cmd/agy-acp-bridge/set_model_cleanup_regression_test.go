package main

import (
	"strings"
	"testing"
)

func TestACPSetModelFailureReleasesSession(t *testing.T) {
	e := startACP(t, "FAKE_SET_MODEL_FAIL", "1")
	out := e.post("set-model-failure", body("["+um("hello")+"]", toolsA))
	if !strings.Contains(out, "fake set_model failure") {
		t.Fatalf("HTTP response lost set_model error: %s", out)
	}

	waitFor(t, "failed session to be removed", func() bool {
		return len(acpSess) == 0 && len(bridges) == 0
	})
	e.waitLog("session/close")
	closes := e.in("session/close")
	if len(closes) != 1 || get(closes[0], "sessionId") != "fake-1" {
		t.Fatalf("session/close calls = %v", closes)
	}
}

func TestACPReopenSetModelFailureDoesNotReuseSession(t *testing.T) {
	e := startACP(t)
	first := um("first")
	history := "[" + first + "," + am("ok") + "," + um("MODE:echo <<second>>") + "]"
	e.post("k", body("["+first+"]", toolsA))
	mu.Lock()
	child := acpc
	mu.Unlock()
	child.stop()
	t.Setenv("FAKE_SET_MODEL_FAIL", "1")

	for i := 0; i < 2; i++ {
		out := e.post("k", body(history, toolsA))
		if !strings.Contains(out, "fake set_model failure") {
			t.Fatalf("attempt %d: expected set_model failure, got %s", i+1, out)
		}
	}
	if prompts := promptTexts(e); len(prompts) != 1 {
		t.Fatalf("sent prompt with unconfirmed model: %v", prompts)
	}
	mu.Lock()
	child = acpc
	mu.Unlock()
	child.stop()
	t.Setenv("FAKE_SET_MODEL_FAIL", "0")
	out := e.post("k", body(history, toolsA))
	if reply := parseReply(t, out); reply.text != "second" {
		t.Fatalf("recovery: %s", out)
	}
	prompts := promptTexts(e)
	if len(prompts) != 2 || !strings.Contains(prompts[1], "first") {
		t.Fatalf("recovery did not send full history: %v", prompts)
	}
}
