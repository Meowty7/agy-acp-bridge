package main

import (
	"strings"
	"testing"
)

func TestBackgroundResultNoticeGuards(t *testing.T) {
	for _, tc := range []struct {
		name, role, text string
		want             bool
	}{
		{"shell", "user", `<background-result kind="shell" id="sh_1" state="completed" command="ls">files</background-result>`, true},
		{"subagent", "user", `<background-result kind="subagent" sessionID="ses_1" state="completed" description="Fixture">done</background-result>`, true},
		{"other kind", "user", `<background-result kind="other">done</background-result>`, false},
		{"kind not first", "user", `<background-result id="sh_1" kind="shell">done</background-result>`, false},
		{"role", "assistant", `<background-result kind="shell">done</background-result>`, false},
		{"suffix", "user", `<background-result kind="shell">done</background-result> now continue`, false},
		{"suffix with extra closing tag", "user", `<background-result kind="shell">done</background-result> now continue</background-result>`, false},
		{"wrong closing", "user", `<background-result kind="shell">done</shell>`, false},
		{"kind prefix", "user", `<background-result kind="shellfish">done</background-result>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNotice(obj{{"role", tc.role}, {"content", tc.text}}); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestACPBackgroundResultContinuesAndAloneReachesPrompt(t *testing.T) {
	for name, notice := range map[string]string{
		"shell":    `<background-result kind="shell" id="sh_1" state="completed" command="ls">SHELL-DONE</background-result>`,
		"subagent": `<background-result kind="subagent" sessionID="ses_1" state="completed" description="Fixture">AGENT-DONE</background-result>`,
	} {
		t.Run(name, func(t *testing.T) {
			e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
			user := um(`MODE:tool <<alpha|{"x":1};;alpha|{"x":2}>>`)
			first := parseReply(t, e.post("live", body("["+user+"]", toolsA)))
			if len(first.calls) != 2 {
				t.Fatalf("first response: %+v", first)
			}
			history := []string{user, assistantCalls(first.calls), toolJSON(first.calls[0].id, "RESULT-A"), um(notice), toolJSON(first.calls[1].id, "RESULT-B")}
			second := parseReply(t, e.post("live", body("["+strings.Join(history, ",")+"]", toolsA)))
			if second.finish != "stop" || !strings.Contains(second.text, "RESULT-A") || !strings.Contains(second.text, "RESULT-B") || strings.Count(second.text, notice) != 1 {
				t.Fatalf("did not continue with both results and notice: %+v", second)
			}
			if len(e.in("session/new")) != 1 || len(e.in("session/prompt")) != 1 {
				t.Fatal("live turn was replaced")
			}
			parseReply(t, e.post("alone", body("["+um(notice)+"]", toolsA)))
			prompts := promptTexts(e)
			if len(prompts) != 2 || !strings.Contains(prompts[1], notice) {
				t.Fatalf("standalone notice missing from normal prompt: %q", prompts)
			}
		})
	}
}
