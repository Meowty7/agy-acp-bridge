package main

// Regression tests for compaction requests, notices and abandoned turns.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// OpenCode tells a background command's or a subagent's end with a user message of its
// own. After tool results it is part of the same turn, like the catalog notice.
func TestACPShellAndSubagentNoticesAfterToolResultsDoNotAbandonTheTurn(t *testing.T) {
	for name, notice := range map[string]string{
		"shell":    "<shell id=\"sh_1\" state=\"completed\" command=\"sleep 120 && ls\">\nfile-a\n</shell>",
		"subagent": "<subagent sessionID=\"ses_1\" state=\"completed\" description=\"Port it\">\nThe port is done.\n</subagent>",
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLog(t)
			e := startACP(t)
			msgs := um("MODE:tool <<alpha|{}>>")
			r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
			if r1.finish != "tool_calls" {
				t.Fatalf("%+v", r1)
			}
			r2 := parseReply(t, e.post("k", body("["+msgs+","+assistantCalls(r1.calls)+","+toolJSON(r1.calls[0].id, "R")+","+um(notice)+"]", toolsA)))
			if r2.finish != "stop" || !strings.Contains(r2.text, "R\n\n"+notice) {
				t.Errorf("second response: %+v", r2)
			}
			if strings.Contains(logs(), "killing abandoned") || len(e.in("session/new")) != 1 || len(e.in("session/prompt")) != 1 {
				t.Errorf("the turn must go on: %q", logs())
			}
		})
	}
}

func TestOnlyWholeNoticesCount(t *testing.T) {
	for text, want := range map[string]bool{
		"<system-update>\nx\n</system-update>":                  true,
		"  <shell id=\"a\" state=\"completed\">\nx\n</shell>\n": true,
		"<subagent sessionID=\"s\">\nx\n</subagent>":            true,
		"<shell id=\"a\">\nx\n</shell> and now do this":         false,
		"<shell id=\"a\">\nx\n</subagent>":                      false,
		"<shellfish>\nx\n</shellfish>":                          false,
		"please continue":                                       false,
	} {
		if got := isNotice(obj{{"role", "user"}, {"content", text}}); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
	if isNotice(obj{{"role", "assistant"}, {"content", "<system-update>x</system-update>"}}) {
		t.Error("only user messages are notices")
	}
}

// OpenCode's compaction request keeps the session's tool list and says "do not call tools"
// in its text; only text counts as the answer. A model that calls one anyway is told so at
// once, the call never goes to OpenCode, and the reply is the model's text.
func TestACPRequestThatForbidsToolsGetsTextNotToolCalls(t *testing.T) {
	for name, history := range map[string]string{
		"compaction": um("MODE:tool <<alpha|{}>>") + "," + am("did things") + "," + um(testCompactInitial),
		"update":     um("MODE:tool <<alpha|{}>>") + "," + am("did things") + "," + um(testCompactUpdate),
		"its retry":  um("MODE:tool <<alpha|{}>>") + "," + am("did things") + "," + um(testCompactInitial) + "," + um(testCompactRetry),
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLog(t)
			e := startACP(t)
			r := parseReply(t, e.post("k", body("["+history+"]", toolsA)))
			if r.finish != "stop" || len(r.calls) != 0 || !strings.Contains(r.text, noToolsNote) {
				t.Fatalf("response: %+v\n%s", r, logs())
			}
			if p := promptTexts(e); len(p) != 1 || !strings.HasSuffix(p[0], "System: "+noToolsNote) {
				t.Errorf("the prompt must say that tools are off: %q", p)
			}
			mu.Lock()
			n := len(runsByCall)
			mu.Unlock()
			if n != 0 {
				t.Errorf("%d calls left waiting for OpenCode", n)
			}
			// an ordinary request on the same tools is not affected
			r2 := parseReply(t, e.post("k2", body("["+um("MODE:tool <<alpha|{}>>")+"]", toolsA)))
			if r2.finish != "tool_calls" {
				t.Errorf("ordinary request: %+v", r2)
			}
		})
	}
}

// A turn whose tool calls OpenCode never answers must end although agy stays busy: its MCP
// calls time out after three minutes and the model tries something else, again and again.
func TestACPTurnNobodyResumesEndsAlthoughAgyStaysBusy(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	runTTL = 600
	r1 := parseReply(t, e.post("k", body("["+um("MODE:tool <<alpha|{}>> CHATTER")+"]", toolsA)))
	if r1.finish != "tool_calls" {
		t.Fatalf("%+v", r1)
	}
	e.waitLog("EV cancel fake-1")
	if !strings.Contains(logs(), "no activity for 0 min, run stopped") {
		t.Errorf("log %q", logs())
	}
}

// agy gives up on a call OpenCode has not seen yet (the turn is between responses): the
// call must not be handed to OpenCode later.
func TestCallAgyGaveUpOnIsNotSentToOpenCodeLater(t *testing.T) {
	logs := captureLog(t)
	ts := testServer(t)
	cur, _ := newTestRun()
	cur.tools = []any{obj{{"name", "alpha"}}}
	mu.Lock()
	cur.sink = nil // between responses: OpenCode is working on an earlier batch
	mcpRun = cur
	mu.Unlock()
	defer func() { mu.Lock(); cur.kill(""); mcpRun = nil; mu.Unlock() }()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"alpha","arguments":{}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	errc := make(chan error, 1)
	go func() { _, err := ts.Client().Do(req); errc <- err }()
	waitFor(t, "the call to be parked", func() bool { return len(cur.awaiting) == 1 && len(cur.queued) == 1 })
	cancel()
	<-errc
	waitFor(t, "the call to be dropped", func() bool { return len(cur.awaiting) == 0 && len(cur.queued) == 0 && len(runsByCall) == 0 })
	if !strings.Contains(logs(), "gave up on alpha") {
		t.Errorf("log %q", logs())
	}

	// a call OpenCode already has stays: its result still has to find the run
	mu.Lock()
	next := newSink(true, "id", 1, "m")
	cur.sink, next.run = next, cur
	mu.Unlock()
	ctx2, cancel2 := context.WithCancel(context.Background())
	req2, _ := http.NewRequestWithContext(ctx2, "POST", ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"alpha","arguments":{}}}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer tok")
	go func() { _, err := ts.Client().Do(req2); errc <- err }()
	waitFor(t, "the call to reach OpenCode", func() bool { return next.ended })
	cancel2()
	<-errc
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	n := len(runsByCall)
	mu.Unlock()
	if n != 1 {
		t.Errorf("a call OpenCode is working on was forgotten (%d known)", n)
	}
}

// ---- calls slower than agy's three-minute limit ----

func holdFor(t *testing.T, d time.Duration) {
	saved := callHold
	callHold = d
	t.Cleanup(func() { callHold = saved })
}

// agy drops an MCP call after three minutes. Before that the proxy answers "still
// running" with the call's id, and the model fetches the result with wait_result, as
// often as it takes. OpenCode sees one call and answers it once.
func TestACPSlowCallIsHeldAndItsResultFetchedWithWaitResult(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	holdFor(t, 250*time.Millisecond)
	msgs := um("MODE:tool <<alpha|{}>>")
	r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 1 {
		t.Fatalf("%+v", r1)
	}
	e.waitLog("EV tools ocb0 alpha,wait_result")
	waitFor(t, "the model to wait twice", func() bool { return e.count("EV waiting for "+r1.calls[0].id) >= 2 })
	r2 := parseReply(t, e.post("k", body("["+msgs+","+assistantCalls(r1.calls)+","+toolJSON(r1.calls[0].id, "A-result")+"]", toolsA)))
	if r2.text != "[A-result]" || r2.finish != "stop" {
		t.Errorf("second response: %+v", r2)
	}
	if strings.Contains(logs(), "killing abandoned") || len(e.in("session/prompt")) != 1 || e.count("EV calling alpha") != 1 {
		t.Errorf("one turn, one call: %q\n%s", logs(), strings.Join(e.lines(), "\n"))
	}
	if e.count("EV permission mcp_ocb0_wait_result true") < 2 {
		t.Errorf("wait_result is the session's own tool:\n%s", strings.Join(e.lines(), "\n"))
	}
}

func mcpCall(t *testing.T, ts interface{ Client() *http.Client }, url string, id int, name, args string) string {
	t.Helper()
	req, _ := http.NewRequest("POST", url+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":`+stringify(float64(id))+`,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return b.String()
}

// The same in print mode, step by step: the held call's answer names the id, a result that
// arrives while nobody waits is kept, and wait_result hands it over under its own request id.
func TestHeldCallKeepsItsResultUntilWaitResultAsksForIt(t *testing.T) {
	ts := testServer(t)
	holdFor(t, 150*time.Millisecond)
	cur, s := newTestRun()
	cur.tools = []any{obj{{"name", "alpha"}}}
	mu.Lock()
	mcpRun = cur
	mu.Unlock()
	defer func() { mu.Lock(); cur.kill(""); mcpRun = nil; mu.Unlock() }()

	first := mcpCall(t, ts, ts.URL, 1, "alpha", `{}`)
	waitFor(t, "the call to reach OpenCode", func() bool { return s.ended })
	mu.Lock()
	id := cur.awaiting[0].id
	mu.Unlock()
	want := `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"Still running after 0 s. The result is not lost: call wait_result with {\"id\":\"` + id + `\"} to wait for it, and again if it is still running then. Do not make the original call again."}]}}`
	if first != want {
		t.Fatalf("held call:\n got %s\nwant %s", first, want)
	}
	// still nothing: wait_result holds for as long, then says the same
	if again := mcpCall(t, ts, ts.URL, 2, "wait_result", `{"id":"`+id+`"}`); again != strings.Replace(want, `"id":1,`, `"id":2,`, 1) {
		t.Errorf("wait before the result: %s", again)
	}
	mu.Lock()
	cur.resume([]any{toolMsg(id, "RESULT")}, newSink(true, "id", 1, "m"), nil)
	mu.Unlock()
	if got, w := mcpCall(t, ts, ts.URL, 3, "wait_result", `{"id":"`+id+`"}`), `{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"RESULT"}]}}`; got != w {
		t.Errorf("wait after the result: %s", got)
	}
	for _, args := range []string{`{"id":"` + id + `"}`, `{"id":"call_nope"}`, `{}`} {
		if got := mcpCall(t, ts, ts.URL, 4, "wait_result", args); !strings.Contains(got, `"isError":true`) || !strings.Contains(got, "no call with this id is waiting") {
			t.Errorf("wait_result %s: %s", args, got)
		}
	}
	mu.Lock()
	n := len(runsByCall) + len(cur.awaiting) + len(cur.heldCalls)
	mu.Unlock()
	if n != 0 {
		t.Errorf("%d entries left", n)
	}
}

// wait_result is offered next to OpenCode's tools, unless OpenCode has a tool of that name.
func TestWaitResultIsListedWithTheTools(t *testing.T) {
	ts := testServer(t)
	r, _ := newTestRun()
	mu.Lock()
	mcpRun = r
	mu.Unlock()
	defer func() { mu.Lock(); r.kill(""); mcpRun = nil; mu.Unlock() }()
	list := func() string {
		_, body, _ := do(t, ts, "POST", "/mcp", `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
		return body
	}
	r.tools = []any{obj{{"name", "alpha"}}}
	if b := list(); !strings.HasSuffix(b, `{"name":"wait_result","description":"Waits for the result of an earlier tool call that answered \"Still running\". Pass the id from that answer.","inputSchema":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}}]}}`) {
		t.Errorf("list %s", b)
	}
	mu.Lock()
	r.tools = []any{obj{{"name", "wait_result"}, {"description", "OpenCode's own"}}}
	mu.Unlock()
	if b := list(); strings.Count(b, `"name":"wait_result"`) != 1 || !strings.Contains(b, "OpenCode's own") {
		t.Errorf("OpenCode's tool of the same name wins: %s", b)
	}
}

// ---- prompts longer than agy keeps ----

func promptMaxFor(t *testing.T, n int) {
	saved := promptMax
	promptMax = n
	t.Cleanup(func() { promptMax = saved })
}

func TestSplitPromptCutsAtParagraphsAndLosesNothing(t *testing.T) {
	if got := splitPrompt("short", 100); len(got) != 1 || got[0] != "short" {
		t.Errorf("a prompt that fits: %q", got)
	}
	var paras []string
	for i := 0; i < 40; i++ {
		paras = append(paras, fmt.Sprintf("User: paragraph %02d says ñandú and more", i))
	}
	paras = append(paras, strings.Repeat("é", 300)) // no place to cut: cut between characters, not inside one
	text := strings.Join(paras, "\n\n")
	parts := splitPrompt(text, 200)
	if len(parts) < 5 {
		t.Fatalf("%d parts", len(parts))
	}
	for i, p := range parts {
		if len(p) > 200 || p == "" || !utf8.ValidString(p) {
			t.Errorf("part %d: %d bytes, valid=%v", i, len(p), utf8.ValidString(p))
		}
		if i < 5 && !strings.HasPrefix(p, "User: paragraph") {
			t.Errorf("part %d does not start at a paragraph: %q", i, p[:20])
		}
	}
	if strings.ReplaceAll(strings.Join(parts, ""), "\n", "") != strings.ReplaceAll(text, "\n", "") {
		t.Error("text was lost or reordered")
	}
}

// agy drops what a turn's text has beyond 192 KB, without an error. A long history (a model
// switch, a restart) goes in several turns: OpenCode sees only the answer to the last one,
// and a tool call the model tries while the context loads receives only the loading note.
func TestACPLongPromptGoesInSeveralTurns(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	promptMaxFor(t, 400)
	var filler []string
	for i := 0; i < 24; i++ {
		filler = append(filler, fmt.Sprintf("note %02d: nothing of interest in this line", i))
	}
	msgs := um("MODE:tool <<alpha|{}>>\n\n"+strings.Join(filler, "\n\n")) + `,{"role":"assistant","content":"noted"},` + um("MODE:echo <<the answer>>")
	r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
	if r1.text != "the answer" || r1.finish != "stop" || r1.think != "" || len(r1.calls) != 0 {
		t.Fatalf("only the last turn's answer goes to OpenCode: %+v", r1)
	}
	prompts := e.in("session/prompt")
	if len(prompts) < 3 {
		t.Fatalf("%d prompts", len(prompts))
	}
	all := ""
	for i, p := range prompts {
		txt := toStr(get(get(p, "prompt").([]any)[0], "text"))
		all += txt
		last := i == len(prompts)-1
		if len(txt) > 400+500 || strings.Contains(txt, "Reply with exactly: OK") == last || !strings.Contains(txt, fmt.Sprintf("[Context part %d of %d", i+1, len(prompts))) {
			t.Errorf("prompt %d of %d (%d bytes): %q", i+1, len(prompts), len(txt), txt)
		}
	}
	at := 0
	for _, f := range append(filler, "Assistant: noted", "User: MODE:echo <<the answer>>") {
		i := strings.Index(all[at:], f)
		if i < 0 || strings.Count(all, f) != 1 {
			t.Fatalf("%q is missing, repeated or out of order", f)
		}
		at += i
	}
	if e.count("EV permission mcp_ocb0_alpha true") != 1 || e.count("EV calling alpha") != 1 ||
		e.count("EV tool error alpha") != 1 || e.count("EV result alpha "+primingNote) != 1 {
		t.Errorf("a call made while the context loads must receive the loading error:\n%s", strings.Join(e.lines(), "\n"))
	}
	if !strings.Contains(logs(), fmt.Sprintf("goes in %d turns", len(prompts))) || strings.Contains(logs(), "corrective prompt") ||
		!strings.Contains(logs(), "call during context loading answered with the loading note") {
		t.Errorf("log: %s", logs())
	}
	// the session is the conversation's from here on: the next request sends only what is new
	r2 := parseReply(t, e.post("k", body("["+msgs+`,{"role":"assistant","content":"the answer"},`+um("MODE:echo <<again>>")+"]", toolsA)))
	if r2.text != "again" || len(e.in("session/prompt")) != len(prompts)+1 || len(e.in("session/new")) != 1 {
		t.Errorf("follow-up: %+v, %d prompts, %d sessions", r2, len(e.in("session/prompt")), len(e.in("session/new")))
	}
}

func TestACPLoadingRejectsOtherTools(t *testing.T) {
	for _, tc := range []struct{ mode, event string }{
		{"builtin", "EV permission run_command false"},
		{"global", "EV permission mcp_opencode_read false"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Setenv("AGY_PROXY_ACP_BUILTINS", "allow")
			e := startACP(t)
			promptMaxFor(t, 300)
			msgs := um("MODE:"+tc.mode+" "+strings.Repeat("filler line of some length\n\n", 20)) + "," + um("MODE:echo <<done>>")
			r := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
			if r.text != "done" || len(r.calls) != 0 || e.count(tc.event) != 1 {
				t.Errorf("reply %+v, events:\n%s", r, strings.Join(e.lines(), "\n"))
			}
		})
	}
}

// An API error while the context loads ends the request with that error.
func TestACPErrorWhileTheContextLoadsEndsTheTurn(t *testing.T) {
	e := startACP(t)
	promptMaxFor(t, 300)
	msgs := um("MODE:apionce "+strings.Repeat("filler line of some length\n\n", 20)) + "," + um("MODE:echo <<never>>")
	r := parseReply(t, e.post("k", body("["+msgs+"]", "")))
	if !strings.Contains(r.raw, "API error 400 INVALID_ARGUMENT: bad schema") || strings.Contains(r.raw, "never") || len(e.in("session/prompt")) != 1 {
		t.Errorf("%d prompts, reply %s", len(e.in("session/prompt")), r.raw)
	}
}

// Print mode: the parts are user events on the same stdin, each answered with its own
// result; only the last one's output and result count.
func TestPrintLongPromptGoesAsSeveralUserEvents(t *testing.T) {
	log := useStubAgy(t, "multi")
	promptMaxFor(t, 60)
	sessions, sessionOrder = map[string][]conv{}, nil
	prompt := "User: first paragraph of the history\n\nAssistant: second paragraph of the history\n\nUser: the request itself"
	mu.Lock()
	s := newSink(true, "id", 1, "m")
	r := startRun(startOpts{model: "m", prompt: prompt, fullPrompt: prompt, key: "k", sink: s})
	mu.Unlock()
	waitFor(t, "the run to finish", func() bool { return s.ended })
	got := text(s)
	if !strings.Contains(got, `"content":"reply 3"`) || strings.Contains(got, "reply 1") || strings.Contains(got, "reply 2") || !strings.Contains(got, `"finish_reason":"stop"`) {
		t.Errorf("response: %s", got)
	}
	var events []string
	for _, l := range strings.Split(strings.TrimPrefix(strings.SplitN(log(), "STDIN: ", 2)[1], ""), "\n") {
		if strings.HasPrefix(l, "{") {
			events = append(events, toStr(get(get(mustParse(t, l), "message"), "content")))
		}
	}
	if len(events) != 3 || !strings.Contains(events[0], "[Context part 1 of 3") || !strings.Contains(events[0], "first paragraph") || !strings.HasSuffix(events[0], "Reply with exactly: OK]") ||
		!strings.Contains(events[1], "second paragraph") || !strings.Contains(events[2], "[Context part 3 of 3") || !strings.HasSuffix(events[2], "User: the request itself") {
		t.Errorf("events: %q", events)
	}
	mu.Lock()
	defer mu.Unlock()
	if r.priming != 0 || len(sessions["k"]) != 1 {
		t.Errorf("priming %d, sessions %+v", r.priming, sessions["k"])
	}
}

// A bridged call made while the context loads is refused at once and never reaches OpenCode.
func TestToolCallWhileTheContextLoadsIsRefused(t *testing.T) {
	ts := testServer(t)
	cur, s := newTestRun()
	cur.tools = []any{obj{{"name", "alpha"}}}
	cur.priming = 1
	mu.Lock()
	mcpRun = cur
	mu.Unlock()
	defer func() { mu.Lock(); cur.kill(""); mcpRun = nil; mu.Unlock() }()
	got := mcpCall(t, ts, ts.URL, 1, "alpha", `{}`)
	if !strings.Contains(got, `"isError":true`) || !strings.Contains(got, "still being loaded") || s.ended || len(cur.awaiting) != 0 {
		t.Errorf("%s", got)
	}
}
