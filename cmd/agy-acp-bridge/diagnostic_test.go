package main

import (
	"strings"
	"testing"
)

func TestAbandonReason(t *testing.T) {
	tool := func(id string) any { return obj{{"role", "tool"}, {"tool_call_id", id}} }
	msg := func(role, text string) any { return obj{{"role", role}, {"content", text}} }
	live := map[string]bool{"a": true}
	for _, tc := range []struct {
		name           string
		msgs, recorded []any
		want           string
	}{
		{"duplicate precedence", []any{tool("a"), msg("user", "hi")}, []any{tool("a"), msg("user", "hi")}, "duplicate_request"},
		{"duplicate with assistant reply", []any{tool("a"), msg("assistant", "hi")}, []any{tool("a")}, "duplicate_request"},
		{"duplicate with multiple assistant replies", []any{tool("a"), msg("assistant", "one"), msg("assistant", "two")}, []any{tool("a")}, "duplicate_request"},
		{"assistant then user is new", []any{tool("a"), msg("assistant", "hi"), msg("user", "new")}, []any{tool("a")}, "followed_by_assistant"},
		{"unrecognized notice", []any{tool("a"), msg("user", "<unknown>")}, nil, "followed_by_notice unrecognized"},
		{"less than with space", []any{tool("a"), msg("user", "< 100 resultados")}, nil, "followed_by_user"},
		{"less than without space", []any{tool("a"), msg("user", "<100 resultados")}, nil, "followed_by_user"},
		{"user", []any{tool("a"), msg("user", "hi")}, nil, "followed_by_user"},
		{"assistant", []any{tool("a"), msg("assistant", "hi")}, nil, "followed_by_assistant"},
		{"system", []any{tool("a"), msg("developer", "hi")}, nil, "followed_by_system"},
		{"other tools", []any{tool("a"), tool("b")}, nil, "followed_by_tool_other"},
		{"other", []any{tool("a"), msg("user", "<system-update>ok</system-update>")}, nil, "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := abandonReason(tc.msgs, tc.recorded, live); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestNoResumeReason(t *testing.T) {
	reject := func(c *conv) string {
		switch c.id {
		case "reject":
			return "tools_changed"
		case "lost":
			return "session_lost"
		default:
			return ""
		}
	}
	for _, tc := range []struct {
		name, key string
		list      []conv
		hashes    []string
		want      string
	}{
		{"no key", "", nil, []string{"a"}, "no_key"},
		{"unknown", "k", nil, []string{"a"}, "key_unknown"},
		{"nothing new", "k", []conv{{model: "m", hashes: []string{"a"}}}, []string{"a"}, "nothing_new"},
		{"model", "k", []conv{{model: "n"}}, []string{"a"}, "model_changed"},
		{"tools", "k", []conv{{id: "reject", model: "m", hashes: []string{"a"}}}, []string{"a", "b"}, "tools_changed"},
		{"lost session", "k", []conv{{id: "lost", model: "m", hashes: []string{"a"}}}, []string{"a", "b"}, "session_lost"},
		{"assistant reply only", "k", []conv{{model: "m", hashes: []string{"a"}}}, []string{"a", "assistant"}, "nothing_new"},
		{"multiple assistant replies", "k", []conv{{model: "m", hashes: []string{"a"}}}, []string{"a", "assistant", "assistant"}, "other"},
		{"multiple assistant replies with changed tools", "k", []conv{{id: "reject", model: "m", hashes: []string{"a"}}}, []string{"a", "assistant", "assistant"}, "tools_changed"},
		{"assistant then user", "k", []conv{{model: "m", hashes: []string{"a"}}}, []string{"a", "assistant", "b"}, "other"},
		{"nothing new precedes lost", "k", []conv{{id: "lost", model: "m", hashes: []string{"a"}}}, []string{"a", "assistant"}, "nothing_new"},
		{"lost precedes tools", "k", []conv{{id: "reject", model: "m", hashes: []string{"a"}}, {id: "lost", model: "m", hashes: []string{"a"}}}, []string{"a", "b"}, "session_lost"},
		{"shorter", "k", []conv{{model: "m", hashes: []string{"a", "b"}}}, []string{"a"}, "history_shorter"},
		{"edited", "k", []conv{{model: "m", hashes: []string{"x"}}}, []string{"a", "b"}, "history_edited"},
		{"tools precedes edited", "k", []conv{{model: "m", hashes: []string{"x"}}, {id: "reject", model: "m", hashes: []string{"a"}}}, []string{"a", "b"}, "tools_changed"},
		{"other", "k", []conv{{model: "m", hashes: []string{"a"}}}, []string{"a", "b"}, "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msgs := make([]any, len(tc.hashes))
			for i, h := range tc.hashes {
				role := "user"
				if h == "assistant" {
					role = "assistant"
				}
				msgs[i] = obj{{"role", role}}
			}
			got, _, _ := noResumeReason(tc.key, "m", msgs, tc.hashes, tc.list, reject)
			if got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestACPDiagnosticLogging(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	first := um("MODE:echo <<private-first>>")
	e.post("diagnostic-key", body("["+first+"]", toolsA))
	if !strings.Contains(logs(), "new session for diagnost: reason=key_unknown stored=0 prefix_matched=0") {
		t.Errorf("missing key_unknown diagnostic: %q", logs())
	}
	changed := strings.Replace(toolsA, `"alpha"`, `"beta"`, 1)
	e.post("diagnostic-key", body("["+first+","+am("private-first")+","+um("private-second")+"]", changed))
	if !strings.Contains(logs(), "reason=tools_changed") {
		t.Errorf("missing tools_changed diagnostic: %q", logs())
	}
}

func TestACPAbandonDiagnosticPrivacy(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	first := um("MODE:tool <<alpha|{}>>")
	r := parseReply(t, e.post("k", body("["+first+"]", toolsA)))
	e.post("k", body("["+first+","+assistantCalls(r.calls)+","+toolJSON(r.calls[0].id, "private-result")+","+um("private-followup")+"]", toolsA))
	for _, line := range strings.Split(logs(), "\n") {
		if strings.Contains(line, "killing abandoned run") {
			if !strings.Contains(line, "reason=followed_by_user") || strings.Contains(line, "private-") || strings.Contains(line, "MODE:tool") {
				t.Fatalf("bad abandonment diagnostic: %q", line)
			}
			return
		}
	}
	t.Fatal("missing abandonment diagnostic")
}
