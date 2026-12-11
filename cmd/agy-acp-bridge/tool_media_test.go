package main

import (
	"os"
	"strings"
	"testing"
)

const (
	testPNG1 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
	testPNG2 = "iVBORw0="
	toolsAB  = `[{"type":"function","function":{"name":"alpha","description":"d","parameters":{"type":"object","properties":{"x":{"type":"number"}}}}},{"type":"function","function":{"name":"beta","description":"d","parameters":{"type":"object","properties":{"x":{"type":"number"}}}}}]`
)

func toolMediaMsg(dataURLs ...string) string {
	parts := []any{obj{{"type", "text"}, {"text", "Attached media from tool result:"}}}
	for _, u := range dataURLs {
		parts = append(parts, obj{{"type", "image_url"}, {"image_url", obj{{"url", u}}}})
	}
	return stringify(obj{{"role", "user"}, {"content", parts}})
}

func mcpContents(e *acpEnv, toolName string) [][]any {
	var out [][]any
	prefix := "EV mcp_content " + toolName + " "
	for _, l := range e.lines() {
		if strings.HasPrefix(l, prefix) {
			out = append(out, mustParse(e.t, strings.TrimPrefix(l, prefix)).([]any))
		}
	}
	return out
}

// (a) A waiting run whose tool result is followed by OpenCode's synthetic media message
// must resume instead of being abandoned.
func TestACPToolResultMediaResumesWaitingRun(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	u := um("MODE:tool <<alpha|{}>>")
	r1 := parseReply(t, e.post("k", body("["+u+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 1 {
		t.Fatalf("expected 1 tool call, got %+v", r1)
	}

	history := []string{
		u,
		assistantCalls(r1.calls),
		toolJSON(r1.calls[0].id, "Media attached in the following user message."),
		toolMediaMsg("data:image/png;base64," + testPNG1),
	}
	r2 := parseReply(t, e.post("k", body("["+strings.Join(history, ",")+"]", toolsA)))
	if r2.finish != "stop" {
		t.Fatalf("expected stop, got %+v\nlogs:\n%s", r2, logs())
	}
	if strings.Contains(logs(), "killing abandoned run") {
		t.Fatalf("run was abandoned:\n%s", logs())
	}
	if cancels := e.in("session/cancel"); len(cancels) != 0 {
		t.Fatalf("unexpected session/cancel: %v", cancels)
	}
	if prompts := e.in("session/prompt"); len(prompts) != 1 {
		t.Fatalf("expected single session/prompt (live resume), got %d", len(prompts))
	}
	for _, p := range promptTexts(e) {
		if strings.Contains(p, "The latest user message replaces") {
			t.Fatalf("unexpected latest-user-message notice in prompt: %q", p)
		}
	}

	contents := mcpContents(e, "alpha")
	if len(contents) != 1 {
		t.Fatalf("expected 1 MCP content reply for alpha, got %d (%v)", len(contents), contents)
	}
	blocks := contents[0]
	if len(blocks) != 2 {
		t.Fatalf("expected text + image blocks, got %s", stringify(blocks))
	}
	if get(blocks[0], "type") != "text" || get(blocks[0], "text") != "Media attached below." {
		t.Errorf("unexpected text block: %s", stringify(blocks[0]))
	}
	if get(blocks[1], "type") != "image" || get(blocks[1], "mimeType") != "image/png" || get(blocks[1], "data") != testPNG1 {
		t.Errorf("unexpected image block: %s", stringify(blocks[1]))
	}
}

// (b) Two consecutive tool results (two parked calls) followed by one media message:
// both results delivered, images attached to the last one.
func TestACPConsecutiveToolResultsAttachMediaToLast(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	u := um(`MODE:tool STAGGER:40,0 <<alpha|{"x":1};;beta|{"x":2}>>`)
	r1 := parseReply(t, e.post("k", body("["+u+"]", toolsAB)))
	if r1.finish != "tool_calls" || len(r1.calls) != 2 {
		t.Fatalf("expected 2 tool calls, got %+v", r1)
	}

	history := []string{
		u,
		assistantCalls(r1.calls),
		toolJSON(r1.calls[0].id, "Media attached in the following user message."),
		toolJSON(r1.calls[1].id, "Real text from second tool"),
		toolMediaMsg("data:image/png;base64,"+testPNG1, "data:image/jpeg;base64,"+testPNG2),
	}
	r2 := parseReply(t, e.post("k", body("["+strings.Join(history, ",")+"]", toolsAB)))
	if r2.finish != "stop" {
		t.Fatalf("expected stop, got %+v\nlogs:\n%s", r2, logs())
	}
	if strings.Contains(logs(), "killing abandoned run") || len(e.in("session/cancel")) != 0 {
		t.Fatalf("run was abandoned:\n%s", logs())
	}

	firstContents := mcpContents(e, toStr(r1.calls[0].name))
	lastContents := mcpContents(e, toStr(r1.calls[1].name))
	if len(firstContents) != 1 || len(lastContents) != 1 {
		t.Fatalf("expected 1 reply each, got first=%d last=%d", len(firstContents), len(lastContents))
	}
	if len(firstContents[0]) != 1 || get(firstContents[0][0], "text") != "Media attached below." {
		t.Errorf("first tool result should have replaced placeholder only, got %s", stringify(firstContents[0]))
	}
	lastBlocks := lastContents[0]
	if len(lastBlocks) != 3 {
		t.Fatalf("last tool result should have text + 2 images, got %s", stringify(lastBlocks))
	}
	if get(lastBlocks[0], "type") != "text" || get(lastBlocks[0], "text") != "Real text from second tool" {
		t.Errorf("real text on second tool should be kept, got %s", stringify(lastBlocks[0]))
	}
	if get(lastBlocks[1], "type") != "image" || get(lastBlocks[1], "mimeType") != "image/png" || get(lastBlocks[1], "data") != testPNG1 {
		t.Errorf("unexpected first image block: %s", stringify(lastBlocks[1]))
	}
	if get(lastBlocks[2], "type") != "image" || get(lastBlocks[2], "mimeType") != "image/jpeg" || get(lastBlocks[2], "data") != testPNG2 {
		t.Errorf("unexpected second image block: %s", stringify(lastBlocks[2]))
	}
}

// (c) A real user message containing text and an image after tool results still abandons the run.
func TestACPRealUserWithImageStillAbandonsRun(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	u := um("MODE:tool <<alpha|{}>>")
	r1 := parseReply(t, e.post("k", body("["+u+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 1 {
		t.Fatalf("expected 1 tool call, got %+v", r1)
	}

	realUser := `{"role":"user","content":[{"type":"text","text":"MODE:echo <<after>>"},{"type":"image_url","image_url":{"url":"data:image/png;base64,` + testPNG2 + `"}}]}`
	history := []string{
		u,
		assistantCalls(r1.calls),
		toolJSON(r1.calls[0].id, "R1"),
		realUser,
	}
	r2 := parseReply(t, e.post("k", body("["+strings.Join(history, ",")+"]", toolsA)))
	if r2.finish != "stop" || r2.text != "after" {
		t.Fatalf("unexpected reply: %+v\nlogs:\n%s", r2, logs())
	}
	e.waitLog("EV cancel fake-1")
	if !strings.Contains(logs(), "killing abandoned run") || !strings.Contains(logs(), "reason=followed_by_user") {
		t.Fatalf("expected followed_by_user abandonment in logs:\n%s", logs())
	}
}

// (d) History priming of a new session renders the media message as part of the tool result,
// never as "User:", and keeps the images as image blocks.
func TestACPHistoryPrimingToolMediaRendersAsToolResultWithImages(t *testing.T) {
	e := startACP(t)
	calls := []queuedCall{{id: "call_shot", name: "alpha", args: "{}"}}
	history := []string{
		um("take a screenshot"),
		assistantCalls(calls),
		toolJSON("call_shot", "Media attached in the following user message."),
		toolMediaMsg("data:image/png;base64," + testPNG1),
		am("I see it."),
		um("MODE:echo <<next>>"),
	}
	r := parseReply(t, e.post("k", body("["+strings.Join(history, ",")+"]", toolsA)))
	if r.finish != "stop" || r.text != "next" {
		t.Fatalf("unexpected reply: %+v", r)
	}

	prompts := e.in("session/prompt")
	if len(prompts) != 1 {
		t.Fatalf("expected 1 prompt, got %d", len(prompts))
	}
	blocks := get(prompts[0], "prompt").([]any)
	var textJoined strings.Builder
	var imgs []any
	for _, b := range blocks {
		switch get(b, "type") {
		case "text":
			textJoined.WriteString(toStr(get(b, "text")))
		case "image":
			imgs = append(imgs, b)
		}
	}
	fullText := textJoined.String()
	if strings.Contains(fullText, "User: Attached media from tool result:") {
		t.Errorf("synthetic media message rendered as User: %q", fullText)
	}
	if strings.Contains(fullText, "Media attached in the following user message.") {
		t.Errorf("unreplaced placeholder in prompt: %q", fullText)
	}
	if !strings.Contains(fullText, "Tool result: Media attached below.") {
		t.Errorf("missing tool result in prompt: %q", fullText)
	}
	if len(imgs) != 1 || get(imgs[0], "mimeType") != "image/png" || get(imgs[0], "data") != testPNG1 {
		t.Errorf("expected preserved image block in prompt, got %s", stringify(imgs))
	}
}

// (e) Commit/lookup consistency: a conversation containing a media message resumes
// with send=1 on the next normal turn.
func TestACPToolMediaCommitAndLookupResumesSendOne(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	u1 := um("MODE:tool <<alpha|{}>>")
	r1 := parseReply(t, e.post("k", body("["+u1+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 1 {
		t.Fatalf("expected 1 tool call, got %+v", r1)
	}

	history := []string{
		u1,
		assistantCalls(r1.calls),
		toolJSON(r1.calls[0].id, "Media attached in the following user message."),
		toolMediaMsg("data:image/png;base64," + testPNG1),
	}
	r2 := parseReply(t, e.post("k", body("["+strings.Join(history, ",")+"]", toolsA)))
	if r2.finish != "stop" {
		t.Fatalf("expected stop on turn 1 resume, got %+v", r2)
	}

	history = append(history, am(r2.text), um("MODE:echo <<followup>>"))
	r3 := parseReply(t, e.post("k", body("["+strings.Join(history, ",")+"]", toolsA)))
	if r3.finish != "stop" || r3.text != "followup" {
		t.Fatalf("unexpected followup reply: %+v\nlogs:\n%s", r3, logs())
	}
	if strings.Contains(logs(), "killing abandoned run") {
		t.Fatalf("turn 1 was abandoned instead of resumed:\n%s", logs())
	}
	if !strings.Contains(logs(), "resume k conv=fake-1 send=1/6\n") {
		t.Fatalf("expected send=1/6 resume in logs:\n%s", logs())
	}
}

func TestIsToolMediaMessage(t *testing.T) {
	imgPart := obj{{"type", "image_url"}, {"image_url", obj{{"url", "data:image/png;base64," + testPNG1}}}}
	filePart := obj{{"type", "file"}, {"file", obj{{"filename", "doc.pdf"}, {"file_data", "data:application/pdf;base64,JVBERi0="}}}}
	header := obj{{"type", "text"}, {"text", "Attached media from tool result:"}}

	for _, tc := range []struct {
		name string
		msg  any
		want bool
	}{
		{"single image", obj{{"role", "user"}, {"content", []any{header, imgPart}}}, true},
		{"file part", obj{{"role", "user"}, {"content", []any{header, filePart}}}, true},
		{"image and file", obj{{"role", "user"}, {"content", []any{header, imgPart, filePart}}}, true},
		{"assistant role", obj{{"role", "assistant"}, {"content", []any{header, imgPart}}}, false},
		{"string content", obj{{"role", "user"}, {"content", "Attached media from tool result:"}}, false},
		{"single part only", obj{{"role", "user"}, {"content", []any{header}}}, false},
		{"wrong header text", obj{{"role", "user"}, {"content", []any{obj{{"type", "text"}, {"text", "Attached media from tool result: "}}, imgPart}}}, false},
		{"trailing text part", obj{{"role", "user"}, {"content", []any{header, imgPart, obj{{"type", "text"}, {"text", "explain"}}}}}, false},
		{"unknown part type", obj{{"role", "user"}, {"content", []any{header, obj{{"type", "unknown"}}}}}, false},
		{"bare string part", obj{{"role", "user"}, {"content", []any{header, "extra"}}}, false},
		{"real user text and image", obj{{"role", "user"}, {"content", []any{obj{{"type", "text"}, {"text", "look at this"}}, imgPart}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isToolMediaMessage(tc.msg); got != tc.want {
				t.Fatalf("isToolMediaMessage() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestACPToolResultNonImageMediaOmitted(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	u := um("MODE:tool <<alpha|{}>>")
	r1 := parseReply(t, e.post("k", body("["+u+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 1 {
		t.Fatalf("expected 1 tool call, got %+v", r1)
	}

	const secretName = "TOP_SECRET_FILE.pdf"
	const secretB64 = "JVBERi0xLjQKSECRET"
	fileMedia := stringify(obj{{"role", "user"}, {"content", []any{
		obj{{"type", "text"}, {"text", "Attached media from tool result:"}},
		obj{{"type", "file"}, {"file", obj{{"filename", secretName}, {"file_data", "data:application/pdf;base64," + secretB64}}}},
	}}})
	history := []string{
		u,
		assistantCalls(r1.calls),
		toolJSON(r1.calls[0].id, "Media attached in the following user message."),
		fileMedia,
	}
	r2 := parseReply(t, e.post("k", body("["+strings.Join(history, ",")+"]", toolsA)))
	if r2.finish != "stop" {
		t.Fatalf("expected stop, got %+v\nlogs:\n%s", r2, logs())
	}
	if strings.Contains(logs(), "killing abandoned run") {
		t.Fatalf("run was abandoned:\n%s", logs())
	}
	if strings.Contains(logs(), secretName) || strings.Contains(logs(), secretB64) {
		t.Fatalf("logs leaked file content:\n%s", logs())
	}

	contents := mcpContents(e, "alpha")
	if len(contents) != 1 || len(contents[0]) != 1 {
		t.Fatalf("expected single text block only, got %s", stringify(contents))
	}
	gotText := toStr(get(contents[0][0], "text"))
	if !strings.Contains(gotText, "Media attached below.") || !strings.Contains(gotText, "Non-image attachment omitted") {
		t.Errorf("unexpected text: %q", gotText)
	}
	if strings.Contains(gotText, secretName) || strings.Contains(gotText, secretB64) {
		t.Errorf("MCP reply leaked file content: %q", gotText)
	}
}

func TestACPToolMediaLogsCountWithoutContentOrTempFiles(t *testing.T) {
	savedImg := imgDir
	imgDir = t.TempDir()
	defer func() { imgDir = savedImg }()

	logs := captureLog(t)
	e := startACP(t)
	u := um("MODE:tool <<alpha|{}>>")
	r1 := parseReply(t, e.post("k", body("["+u+"]", toolsA)))
	history := []string{
		u,
		assistantCalls(r1.calls),
		toolJSON(r1.calls[0].id, "Media attached in the following user message."),
		toolMediaMsg("data:image/png;base64," + testPNG1),
	}
	r2 := parseReply(t, e.post("k", body("["+strings.Join(history, ",")+"]", toolsA)))
	if r2.finish != "stop" {
		t.Fatalf("expected stop, got %+v", r2)
	}
	out := logs()
	if !strings.Contains(out, "tool media delivered n=1\n") {
		t.Errorf("expected count log in:\n%s", out)
	}
	if strings.Contains(out, testPNG1) {
		t.Errorf("logs leaked image base64:\n%s", out)
	}
	if ents, _ := os.ReadDir(imgDir); len(ents) != 0 {
		t.Errorf("ACP tool media should not write temp image files, found %d", len(ents))
	}
}

func TestACPResumedDeltaWithToolMediaOnlyHasNoLatestUserNotice(t *testing.T) {
	e := startACP(t)
	u1 := um("MODE:echo <<init>>")
	e.post("k", body("["+u1+"]", toolsA))

	calls := []queuedCall{{id: "call_1", name: "alpha", args: "{}"}}
	history := []string{
		u1,
		am("init"),
		assistantCalls(calls),
		toolJSON("call_1", "Media attached in the following user message."),
		toolMediaMsg("data:image/png;base64," + testPNG1),
	}
	r2 := parseReply(t, e.post("k", body("["+strings.Join(history, ",")+"]", toolsA)))
	if r2.finish != "stop" {
		t.Fatalf("unexpected reply: %+v", r2)
	}
	prompts := e.in("session/prompt")
	if len(prompts) != 2 {
		t.Fatalf("expected 2 prompts, got %d", len(prompts))
	}
	blocks := get(prompts[1], "prompt").([]any)
	var text strings.Builder
	var imgs int
	for _, b := range blocks {
		if get(b, "type") == "text" {
			text.WriteString(toStr(get(b, "text")))
		} else if get(b, "type") == "image" {
			imgs++
		}
	}
	if strings.Contains(text.String(), "The latest user message replaces") || strings.Contains(text.String(), "User:") {
		t.Errorf("resumed tool-media-only delta had user notice or User: prefix: %q", text.String())
	}
	if !strings.Contains(text.String(), "Tool result: Media attached below.") || imgs != 1 {
		t.Errorf("expected tool result + 1 image, got text=%q imgs=%d", text.String(), imgs)
	}
}

func TestBuildPromptToolMediaPrintBackendAndHistoryOmission(t *testing.T) {
	savedImg := imgDir
	imgDir = t.TempDir()
	defer func() { imgDir = savedImg }()

	msgs := []any{
		obj{{"role", "user"}, {"content", "take shot"}},
		obj{{"role", "assistant"}, {"content", ""}, {"tool_calls", []any{
			obj{{"id", "c1"}, {"type", "function"}, {"function", obj{{"name", "shot"}, {"arguments", "{}"}}}},
		}}},
		obj{{"role", "tool"}, {"tool_call_id", "c1"}, {"content", "Media attached in the following user message."}},
		mustParse(t, toolMediaMsg("data:image/png;base64,"+testPNG1)),
	}
	got := buildPrompt(msgs, false, false)
	if strings.Contains(got, "User: Attached media") || !strings.Contains(got, "Tool result: Media attached below.\n[Attached image: ") {
		t.Fatalf("print buildPrompt = %q", got)
	}

	e := startACP(t, "AGY_PROXY_ACP_HISTORY_IMAGE_THRESHOLD_BYTES", "1")
	calls := []queuedCall{{id: "c1", name: "alpha", args: "{}"}}
	history := []string{
		um("first"),
		assistantCalls(calls),
		toolJSON("c1", "Media attached in the following user message."),
		toolMediaMsg("data:image/png;base64," + testPNG1),
		am("seen"),
		um("MODE:echo <<current>>"),
	}
	e.post("k", body("["+strings.Join(history, ",")+"]", toolsA))
	p := stringify(get(e.in("session/prompt")[0], "prompt"))
	if strings.Contains(p, testPNG1) || strings.Contains(p, "User: Attached media") || !strings.Contains(p, "[Earlier tool image omitted]") {
		t.Fatalf("old tool media not cleanly omitted: %s", p)
	}
}

func TestToolMediaAbandonReasonAndNewUserCount(t *testing.T) {
	media := mustParse(t, toolMediaMsg("data:image/png;base64,"+testPNG1))
	live := map[string]bool{"a": true}
	if got := abandonReason([]any{obj{{"role", "tool"}, {"tool_call_id", "a"}}, media}, nil, live); got == "followed_by_user" {
		t.Fatalf("tool media message must not report followed_by_user: %q", got)
	}
	realUser := obj{{"role", "user"}, {"content", []any{
		obj{{"type", "text"}, {"text", "look"}},
		obj{{"type", "image_url"}, {"image_url", obj{{"url", "data:image/png;base64," + testPNG2}}}},
	}}}
	if got := abandonReason([]any{obj{{"role", "tool"}, {"tool_call_id", "a"}}, media, realUser}, nil, live); got != "followed_by_user" {
		t.Fatalf("real user after tool media got %q, want followed_by_user", got)
	}

	logs := captureLog(t)
	e := startACP(t)
	u := um("MODE:tool <<alpha|{}>>")
	r1 := parseReply(t, e.post("k", body("["+u+"]", toolsA)))
	history := []string{
		u,
		assistantCalls(r1.calls),
		toolJSON(r1.calls[0].id, "Media attached in the following user message."),
		toolMediaMsg("data:image/png;base64," + testPNG1),
		um("MODE:echo <<interrupt>>"),
	}
	r2 := parseReply(t, e.post("k", body("["+strings.Join(history, ",")+"]", toolsA)))
	if r2.finish != "stop" || r2.text != "interrupt" {
		t.Fatalf("unexpected reply: %+v", r2)
	}
	if !strings.Contains(logs(), "new_user=1 ") {
		t.Fatalf("expected new_user=1 (not counting tool media message) in:\n%s", logs())
	}
}
