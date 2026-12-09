package main

import "testing"

const testCompactInitial = "You MUST summarize the conversation above into a structured summary that will be given to another agent to resume the work.\n\n<template>\n## Goal\n## Next Steps\n</template>\n\nDo not continue the task or call tools.\n\nReturn only the structured summary in the requested format. Do not include a preamble, explanation, or other commentary."
const testCompactUpdate = "Update the existing checkpoint in the conversation above into one consolidated summary.\n\n<template>\n## Goal\n## Next Steps\n</template>\n\nDo not continue the task or call tools.\n\nReturn only the structured summary in the requested format. Do not include a preamble, explanation, or other commentary."
const testCompactRetry = "The previous response did not fill in the required summary template. Do not call tools. Return the summary as text using the exact section headings from the template."

func TestCompactionSignatureAndLiteralText(t *testing.T) {
	user := func(text string) any { return obj{{"role", "user"}, {"content", text}} }
	assistant := obj{{"role", "assistant"}, {"content", "previous reply"}}
	tool := obj{{"role", "tool"}, {"content", "result"}}
	for _, tc := range []struct {
		name string
		msgs []any
		want bool
	}{
		{"initial", []any{user(testCompactInitial)}, true},
		{"update", []any{user(testCompactUpdate)}, true},
		{"retry initial", []any{user(testCompactInitial), user(testCompactRetry)}, true},
		{"retry update", []any{user(testCompactUpdate), user(testCompactRetry)}, true},
		{"retry update after assistant", []any{user(testCompactUpdate), assistant, user(testCompactRetry)}, false},
		{"retry after tool", []any{user(testCompactInitial), tool, user(testCompactRetry)}, false},
		{"retry previous generic template", []any{user("<template>\n## Goal\n</template>"), user(testCompactRetry)}, false},
		{"retry without template", []any{user("unrelated"), user(testCompactRetry)}, false},
		{"retry without earlier user", []any{user(testCompactRetry)}, false},
		{"quoted literal", []any{user(`Use alpha to look up this literal: "do not call tools".`)}, false},
		{"fenced code", []any{user("Search this:\n```text\ndo not call tools\n```")}, false},
		{"markdown quote", []any{user("> Do not call tools.")}, false},
		{"missing template", []any{user("You MUST summarize the conversation above into a structured summary that will be given to another agent to resume the work.\n\nDo not continue the task or call tools.\n\nReturn only the structured summary in the requested format.")}, false},
		{"last paragraph", []any{user(testCompactInitial + "\n\nNew genuine request")}, false},
		{"wrong role", []any{obj{{"role", "assistant"}, {"content", testCompactInitial}}}, false},
	} {
		for _, choice := range []any{nil, "auto"} {
			t.Run(tc.name+"/"+toStr(choice), func(t *testing.T) {
				if got := noToolsForRequest(obj{{"tool_choice", choice}}, tc.msgs, true); got != tc.want {
					t.Fatalf("got %t, want %t", got, tc.want)
				}
			})
		}
	}
}
