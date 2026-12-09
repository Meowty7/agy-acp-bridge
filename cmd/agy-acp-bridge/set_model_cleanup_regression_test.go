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
