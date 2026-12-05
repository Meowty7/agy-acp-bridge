package main

import (
	"strings"
	"testing"
)

var trimSample = "# Role\nBe brief.\n\n<available_skills>\n" +
	"  <skill>\n    <id>sample-doc</id>\n    <name>sample-doc</name>\n    <description>Word files. LONG-SKILL-DESCRIPTION " + strings.Repeat("pad ", 100) + "</description>\n  </skill>\n" +
	"  <skill>\n    <id>sample-b</id>\n    <description>Search. OTHER-DESCRIPTION</description>\n  </skill>\n" +
	"</available_skills>\n\n## Middle\nKeep me.\n\n<mcp_instructions>\n" +
	"  <server name=\"sample-a\">\n    A-USAGE-NOTES " + strings.Repeat("pad ", 100) + "\n  </server>\n" +
	"  <server name=\"sample-b\">\n    B-USAGE-NOTES\n  </server>\n" +
	"</mcp_instructions>\n\nTail stays."

func withTrim(t *testing.T, v string) {
	old := acpTrim
	acpTrim = v
	t.Cleanup(func() { acpTrim = old })
}

func TestTrimSystemTextKeepsNamesDropsBodies(t *testing.T) {
	withTrim(t, "skills,mcp")
	got := trimSystemText(trimSample)
	for _, gone := range []string{"LONG-SKILL-DESCRIPTION", "OTHER-DESCRIPTION", "A-USAGE-NOTES", "B-USAGE-NOTES"} {
		if strings.Contains(got, gone) {
			t.Errorf("%s survived:\n%s", gone, got)
		}
	}
	for _, kept := range []string{"# Role\nBe brief.", "## Middle\nKeep me.", "Tail stays.", "sample-doc, sample-b", "sample-a, sample-b",
		"<available_skills>", "</available_skills>", "<mcp_instructions>", "</mcp_instructions>", "skill tool", "search({ namespace"} {
		if !strings.Contains(got, kept) {
			t.Errorf("missing %q:\n%s", kept, got)
		}
	}
	if len(got) >= len(trimSample) {
		t.Errorf("not shorter: %d >= %d", len(got), len(trimSample))
	}
}

func TestTrimSystemTextSelectiveAndOff(t *testing.T) {
	withTrim(t, "skills")
	got := trimSystemText(trimSample)
	if strings.Contains(got, "LONG-SKILL-DESCRIPTION") || !strings.Contains(got, "A-USAGE-NOTES") {
		t.Errorf("skills only:\n%s", got)
	}
	withTrim(t, "mcp")
	got = trimSystemText(trimSample)
	if !strings.Contains(got, "LONG-SKILL-DESCRIPTION") || strings.Contains(got, "A-USAGE-NOTES") {
		t.Errorf("mcp only:\n%s", got)
	}
	withTrim(t, "off")
	if got := trimSystemText(trimSample); got != trimSample {
		t.Errorf("off changed the text")
	}
}

func TestTrimSystemTextNeverGrowsABlock(t *testing.T) {
	withTrim(t, "skills,mcp")
	in := "<available_skills><id>a</id></available_skills>\n<mcp_instructions><server name=\"x\">y</server></mcp_instructions>"
	if got := trimSystemText(in); got != in {
		t.Errorf("tiny blocks must stay as they are:\n%s", got)
	}
}

func TestTrimSystemTextKeepsBlocksWithoutNames(t *testing.T) {
	withTrim(t, "skills,mcp")
	in := "<available_skills>\nfree text\n</available_skills>\n<mcp_instructions>\nNever guess.\n</mcp_instructions>"
	if got := trimSystemText(in); got != in {
		t.Errorf("blocks without ids/server names must stay whole:\n%s", got)
	}
}

func TestTrimSystemMessagesCopiesAndHandlesParts(t *testing.T) {
	withTrim(t, "skills,mcp")
	strMsg := obj{{"role", "system"}, {"content", trimSample}}
	partsMsg := obj{{"role", "developer"}, {"content", []any{obj{{"type", "text"}, {"text", trimSample}}, obj{{"type", "text"}, {"text", "plain"}}}}}
	user := obj{{"role", "user"}, {"content", "<available_skills><id>a</id></available_skills>"}}
	in := []any{strMsg, partsMsg, user}
	out := trimSystem(in)
	if strings.Contains(toStr(get(out[0], "content")), "LONG-SKILL-DESCRIPTION") {
		t.Error("string content not trimmed")
	}
	parts := get(out[1], "content").([]any)
	if strings.Contains(toStr(get(parts[0], "text")), "A-USAGE-NOTES") || get(parts[1], "text") != "plain" {
		t.Errorf("parts content: %v", parts)
	}
	if get(out[2], "content") != get(user, "content") {
		t.Error("a user message must never be trimmed")
	}
	// the caller's messages are untouched (OpenCode history is matched against them)
	if get(in[0], "content") != trimSample || get(get(partsMsg, "content").([]any)[0], "text") != trimSample {
		t.Error("input was modified in place")
	}
	if !(len(trimSystem([]any{user})) == 1) {
		t.Error("no system message")
	}
}

// End to end through the fake agy: the first prompt carries the trimmed system prompt,
// and the second turn resumes the same session (the trimmed text hashes the same each time).
func TestACPFirstPromptIsTrimmed(t *testing.T) {
	sys := agentSystemPrompt()
	sysMsg := `{"role":"system","content":` + stringify(sys) + `}`
	t.Run("default trims", func(t *testing.T) {
		e := startACP(t)
		r := parseReply(t, e.post("k", body("["+sysMsg+","+um("MODE:echo <<ok>>")+"]", toolsA)))
		p := promptTexts(e)[0]
		if r.text != "ok" || strings.Contains(p, "Use when the task involves topic 7;") || !strings.Contains(p, "skill-0, skill-1, skill-2") ||
			!strings.Contains(p, "## Tools\n- tool_0(") || !strings.Contains(p, "User: MODE:echo <<ok>>") {
			t.Errorf("first prompt (%d bytes): %.300q", len(p), p)
		}
		if len(p) > len(sys)*3/4 {
			t.Errorf("prompt %d bytes for a %d-byte system prompt", len(p), len(sys))
		}
		parseReply(t, e.post("k", body("["+sysMsg+","+um("MODE:echo <<ok>>")+","+am("ok")+","+um("MODE:echo <<two>>")+"]", toolsA)))
		if n := len(e.in("session/new")); n != 1 || len(promptTexts(e)[1]) > 400 {
			t.Errorf("second turn: %d sessions, %d-byte prompt", n, len(promptTexts(e)[1]))
		}
	})
	t.Run("off keeps everything", func(t *testing.T) {
		withTrim(t, "off") // the proxy runs in the test process: acpTrim was read at start-up
		e := startACP(t)
		parseReply(t, e.post("k", body("["+sysMsg+","+um("MODE:echo <<ok>>")+"]", toolsA)))
		if p := promptTexts(e)[0]; !strings.Contains(p, "Use when the task involves topic 7;") {
			t.Errorf("off must keep the descriptions")
		}
	})
}
