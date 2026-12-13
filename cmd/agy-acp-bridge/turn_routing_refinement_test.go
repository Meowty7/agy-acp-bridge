package main

// Routing refinements for explicit request kinds: compaction stays tool-free, built-ins
// stay denied during a compaction turn, a primary resume ignores the summary heuristic,
// and a one-shot title/generate turn ends once its tool batch is flushed.

import (
	"strings"
	"testing"
)

// An explicit compaction is tool-free even when the request carries no tools at all:
// nothing may be offered that the turn is supposed to answer without.
func TestACPCompactionKindAlwaysDisablesTools(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")

	parseReply(t, postH(e, "k", body("["+um("MODE:echo <<summary>>")+"]", ""), "X-Agy-Request-Kind", "compaction"))

	pts := promptTexts(e)
	if len(pts) != 1 || !strings.Contains(pts[0], noToolsNote) {
		t.Fatalf("compaction without tools must still disable them: %q\nlogs:\n%s", pts, logs())
	}
	if !strings.Contains(logs(), "summary request answered on conv fake-1, not committed") {
		t.Fatalf("compaction must stay an uncommitted summary:\n%s", logs())
	}
}

// A built-in tool stays denied during an explicit compaction even when the operator
// allowed built-ins for normal turns.
func TestACPCompactionKindDeniesBuiltinsWhenAllowed(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	saved := acpBuiltins
	acpBuiltins = "allow"
	t.Cleanup(func() { acpBuiltins = saved })

	r := parseReply(t, postH(e, "k", body("["+um("MODE:builtin")+"]", toolsA), "X-Agy-Request-Kind", "compaction"))
	if r.text != "builtin:declined" || r.finish != "stop" {
		t.Fatalf("explicit compaction allowed a built-in: %+v\nlogs:\n%s\nagy:\n%s", r, logs(), strings.Join(e.lines(), "\n"))
	}
	if n := e.count("EV permission run_command false"); n != 1 {
		t.Fatalf("run_command denials %d\nagy:\n%s", n, strings.Join(e.lines(), "\n"))
	}
	if n := e.count("EV permission run_command true"); n != 0 {
		t.Fatalf("built-in was forwarded during compaction (%d times)", n)
	}
}

// A compaction turn that resumes an existing conversation is rebuilt in acpTurn from
// deltaPrompt, so the no-tools note appended by forbidTools must survive there too.
func TestACPCompactionResumeKeepsNoToolsNote(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")

	u1, a1 := um("MODE:echo <<first>>"), am("first")
	if r := parseReply(t, postH(e, "k", body("["+u1+"]", toolsA))); r.text != "first" {
		t.Fatalf("t1: %+v", r)
	}
	r := parseReply(t, postH(e, "k", body("["+u1+","+a1+","+um(testCompactInitial)+"]", toolsA), "X-Agy-Request-Kind", "compaction"))
	if r.finish != "stop" {
		t.Fatalf("compaction: %+v\nlogs:\n%s", r, logs())
	}

	pts := promptTexts(e)
	if len(pts) != 2 {
		t.Fatalf("prompts %d: %q", len(pts), pts)
	}
	if !strings.Contains(pts[1], noToolsNote) {
		t.Fatalf("resumed compaction lost the no-tools note: %q\nlogs:\n%s", pts[1], logs())
	}
	if n := len(e.in("session/new")); n != 1 {
		t.Fatalf("compaction should resume the conversation, got %d session/new", n)
	}
}

// The explicit-kind rule is the same on a new request and on a tool resume, so the rule
// itself is checked where it is selected: primary never falls back to prompt text,
// compaction is always tool-free, and tool_choice is still obeyed.
func TestNoToolsForExplicitKinds(t *testing.T) {
	summary := []any{obj{{"role", "user"}, {"content", testCompactInitial}}}
	for _, tc := range []struct {
		name     string
		kind     requestKind
		payload  any
		msgs     []any
		hasTools bool
		want     bool
	}{
		{"primary ignores the summary prompt", kindPrimary, obj{}, summary, true, false},
		{"primary respects tool_choice none", kindPrimary, obj{{"tool_choice", "none"}}, summary, true, true},
		{"primary respects tool_choice required", kindPrimary, obj{{"tool_choice", "required"}}, summary, false, false},
		{"primary respects a forced function", kindPrimary, mustParse(t, `{"tool_choice":{"type":"function","function":{"name":"alpha"}}}`), summary, true, false},
		{"compaction without tools", kindCompaction, obj{}, nil, false, true},
		{"compaction ignores tool_choice required", kindCompaction, obj{{"tool_choice", "required"}}, nil, true, true},
		{"generate ignores the summary prompt", kindGenerate, obj{}, summary, true, false},
		{"title ignores the summary prompt", kindTitle, obj{}, summary, true, false},
		{"auto keeps the legacy heuristic", kindAuto, obj{}, summary, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := noToolsForKind(tc.kind, tc.payload, tc.msgs, tc.hasTools); got != tc.want {
				t.Errorf("got %t, want %t", got, tc.want)
			}
		})
	}
}

// A generate turn's forced output tool is its answer: the tool_calls response is kept,
// the parked calls are released, and the transient run does not linger.
func TestACPGenerateEndsAfterFlushingItsToolBatch(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")

	r := parseReply(t, postH(e, "g", body("["+um("MODE:tool <<alpha|{\"x\":1}>>")+"]", toolsA), "X-Agy-Request-Kind", "generate"))
	if r.finish != "tool_calls" || len(r.calls) != 1 || r.calls[0].id == "" {
		t.Fatalf("generate must answer with its forced tool call: %+v\nlogs:\n%s", r, logs())
	}
	id := r.calls[0].id
	waitFor(t, "the one-shot generate to forget its call", func() bool {
		_, live := runsByCall[id]
		return !live
	})
	// The relay is answered, so agy is not left waiting on a continuation that cannot come.
	e.waitLog("EV result alpha cancelled: the turn was stopped")
}
