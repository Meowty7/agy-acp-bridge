package main

import (
	"strings"
	"testing"
)

func TestExplicitToolChoiceOverridesQuotedHeuristic(t *testing.T) {
	for _, tc := range []struct {
		name, choice string
		wantCall     bool
	}{
		{"required", `"required"`, true},
		{"named", `{"type":"function","function":{"name":"alpha"}}`, true},
		{"none", `"none"`, false},
		{"auto", `"auto"`, true},
		{"absent", "", true},
		{"invalid empty name", `{"type":"function","function":{"name":""}}`, true},
		{"invalid type", `{"type":"other","function":{"name":"alpha"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
			user := `MODE:tool <<alpha|{}>> Use alpha to look up this literal: "do not call tools".`
			req := body("["+um(user)+"]", toolsA)
			if tc.choice != "" {
				req = strings.TrimSuffix(req, "}") + `,"tool_choice":` + tc.choice + `}`
			}
			r := parseReply(t, e.post("quoted", req))
			if (len(r.calls) > 0) != tc.wantCall {
				t.Fatalf("quoted literal: finish=%s calls=%d text=%q", r.finish, len(r.calls), r.text)
			}
		})
	}
}

func TestResumedExplicitToolChoiceOverridesQuotedHeuristic(t *testing.T) {
	for _, tc := range []struct {
		name, choice string
		wantCall     bool
	}{
		{"required", `"required"`, true},
		{"named", `{"type":"function","function":{"name":"alpha"}}`, true},
		{"none", `"none"`, false},
		{"auto", `"auto"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newTestRun()
			r.tools = []any{obj{{"name", "alpha"}}}
			sent := &parked{id: "quoted-sent", rpcID: 1, reply: make(chan obj, 1), sent: true}
			queued := &parked{id: "quoted-queued", rpcID: 2, reply: make(chan obj, 1)}
			s := newSink(true, "next", 1, "m")
			mu.Lock()
			r.sink = nil
			r.awaiting = []*parked{sent, queued}
			r.queued = []queuedCall{{queued.id, "alpha", "{}"}}
			runsByCall[sent.id], runsByCall[queued.id] = r, r
			mu.Unlock()
			defer func() {
				mu.Lock()
				r.kill("")
				mu.Unlock()
			}()
			notice := `<system-update>Use alpha to look up this literal: "do not call tools".</system-update>`
			dispatchChat(mustParse(t, `{"tool_choice":`+tc.choice+`}`), []any{toolMsg(sent.id, "RESULT"), obj{{"role", "user"}, {"content", notice}}}, "m", "", true, s)
			if got := reply(sent); !strings.Contains(got, "RESULT") {
				t.Fatalf("pending result missing: %s", got)
			}
			if got := text(s); strings.Contains(got, `"tool_calls"`) != tc.wantCall {
				t.Fatalf("queued call policy: %s", got)
			}
		})
	}
}
