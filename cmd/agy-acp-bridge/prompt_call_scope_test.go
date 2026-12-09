package main

import (
	"strings"
	"testing"
)

func TestPromptCallIDsFollowNearestDeclaration(t *testing.T) {
	call := func(c ...queuedCall) any { return mustParse(t, assistantCalls(c)) }
	result := func(id, text string) any { return mustParse(t, toolJSON(id, text)) }
	msgs := []any{
		call(queuedCall{"x", "single", "{}"}), result("x", "before"),
		call(queuedCall{"x", "alpha", `{"n":1}`}, queuedCall{"y", "alpha", `{"n":2}`}),
		result("y", "first-y"), result("x", "first-x"),
		call(queuedCall{"x", "single", "{}"}), result("x", "middle"),
		call(queuedCall{"x", "alpha", `{"n":3}`}, queuedCall{"y", "alpha", `{"n":4}`}),
		result("x", "second-x"), result("y", "second-y"),
	}
	got := buildPrompt(msgs, false, false)
	for _, want := range []string{
		"Assistant called tool single with {}\n\nTool result: before",
		`Assistant called tool alpha with {"n":1} [call id: x]`,
		"Tool result: [call id: y] first-y",
		"Tool result: [call id: x] first-x",
		"Assistant called tool single with {}\n\nTool result: middle",
		`Assistant called tool alpha with {"n":3} [call id: x; occurrence: 2]`,
		`Assistant called tool alpha with {"n":4} [call id: y; occurrence: 2]`,
		"Tool result: [call id: x; occurrence: 2] second-x",
		"Tool result: [call id: y; occurrence: 2] second-y",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

func TestPromptDuplicateIDsInBatchFallBack(t *testing.T) {
	msgs := []any{
		mustParse(t, assistantCalls([]queuedCall{{"x", "alpha", "{}"}, {"y", "alpha", "{}"}})),
		mustParse(t, toolJSON("x", "prior")),
		mustParse(t, assistantCalls([]queuedCall{{"x", "alpha", `{"n":1}`}, {"x", "alpha", `{"n":2}`}})),
		mustParse(t, toolJSON("x", "ambiguous")),
	}
	got := buildPrompt(msgs, false, false)
	want := "Assistant called tool alpha with {\"n\":1}\n\nAssistant called tool alpha with {\"n\":2}\n\nTool result: ambiguous"
	if !strings.Contains(got, want) {
		t.Fatalf("duplicate IDs must not imply an association: %q", got)
	}
}
