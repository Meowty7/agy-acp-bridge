package main

import (
	"strings"
	"testing"
)

func switchBody(model, messages string) string {
	return `{"stream":true,"model":"` + model + `","messages":[` + messages + `]}`
}

func TestACPModelSwitchGemini(t *testing.T) {
	for _, target := range []string{"gemini-4-hydrogen-low", "gemini-4-neon-high"} {
		t.Run(target, func(t *testing.T) {
			logs := captureLog(t)
			e := startACP(t)
			u1, a1, u2 := um("MODE:echo <<one>>"), am("one"), um("MODE:echo <<two>>")
			e.post("k", switchBody("gemini-4-neon-medium", u1))
			r := parseReply(t, e.post("k", switchBody(target, u1+","+a1+","+u2)))
			r3 := parseReply(t, e.post("k", switchBody("gemini-4-neon-medium", u1+","+a1+","+u2+","+am("two")+","+um("MODE:echo <<three>>"))))
			p, sm := promptTexts(e), e.in("session/set_model")
			if r.text != "two" || r3.text != "three" || len(e.in("session/new")) != 1 || len(p) != 3 || strings.Contains(p[1], "one") || strings.Contains(p[2], "one") {
				t.Fatalf("responses %+v %+v, prompts %q, new=%d", r, r3, p, len(e.in("session/new")))
			}
			if len(sm) != 3 || get(sm[1], "modelId") != target || get(sm[2], "modelId") != "gemini-4-neon-medium" || get(sm[0], "sessionId") != get(sm[1], "sessionId") || get(sm[1], "sessionId") != get(sm[2], "sessionId") {
				t.Fatalf("set_model: %v", sm)
			}
			if !strings.Contains(logs(), "model gemini-4-neon-medium -> "+target) {
				t.Fatalf("missing switch log: %s", logs())
			}
		})
	}
}

func TestACPModelSwitchClaudeStartsNew(t *testing.T) {
	e := startACP(t)
	u := um("first")
	e.post("k", switchBody("gemini-4-neon-medium", u))
	e.post("k", switchBody("claude-sonnet-5-5-low", u+","+am("ok")+","+um("second")))
	if len(e.in("session/new")) != 2 {
		t.Fatal("Claude must start a new session")
	}
}

func TestACPModelSwitchFailureFallsBack(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "FAKE_SET_MODEL_FAIL_FOR", "gemini-4-hydrogen-low")
	u := um("first")
	e.post("k", switchBody("gemini-4-neon-medium", u))
	out := e.post("k", switchBody("gemini-4-hydrogen-low", u+","+am("ok")+","+um("second")))
	if !strings.Contains(logs(), "reason=model_switch_failed") || len(e.in("session/new")) != 2 || !strings.Contains(out, "fake set_model failure") {
		t.Fatalf("fallback: %s\n%s\n%v", out, logs(), e.in("session/new"))
	}
	sm := e.in("session/set_model")
	if len(sm) != 3 || get(sm[1], "sessionId") != "fake-1" || get(sm[2], "sessionId") != "fake-2" || len(promptTexts(e)) != 1 {
		t.Fatalf("switch and new session selection: %v", sm)
	}
	mu.Lock()
	defer mu.Unlock()
	if s := acpSess["fake-1"]; s == nil || s.users != 0 || s.model != "" || len(sessions["k"]) != 1 {
		t.Fatalf("old session not preserved: %+v, conversations %v", s, sessions["k"])
	}
}
