package main

// Opt-in OpenCode turn handling: X-Agy-Request-Kind and X-Agy-Structured-Errors.
// These tests go through the real handlers and the fake ACP process.

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// postH sends a chat request with the session key and extra headers.
func postH(e *acpEnv, key, body string, hdr ...string) string {
	e.t.Helper()
	h := append([]string{"X-Opencode-Session-Id", key}, hdr...)
	code, out, _ := do(e.t, e.ts, "POST", "/v1/chat/completions", body, h...)
	if code != 200 {
		e.t.Fatalf("status %d: %s", code, out)
	}
	return out
}

// postRepeated sends a chat request with a header repeated as separate fields.
func postRepeated(t *testing.T, e *acpEnv, key, body, name string, values ...string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", e.ts.URL+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	if key != "" {
		req.Header.Set("X-Opencode-Session-Id", key)
	}
	for _, v := range values {
		req.Header.Add(name, v)
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// A primary request is the main conversation even when its text looks like OpenCode's
// compaction prompt: it is committed and the tool heuristic is skipped.
func TestACPExplicitPrimarySkipsSummaryHeuristics(t *testing.T) {
	t.Run("primary overrides the summary prompt", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")

		u1, a1 := um("MODE:echo <<first>>"), am("first")
		if r := parseReply(t, postH(e, "k", body("["+u1+"]", toolsA), "X-Agy-Request-Kind", "primary")); r.text != "first" {
			t.Fatalf("t1: %+v", r)
		}
		u2 := um(testCompactInitial)
		if r := parseReply(t, postH(e, "k", body("["+u1+","+a1+","+u2+"]", toolsA), "X-Agy-Request-Kind", "primary")); r.finish != "stop" {
			t.Fatalf("t2: %+v", r)
		}
		u3 := um("MODE:echo <<third>>")
		if r := parseReply(t, postH(e, "k", body("["+u1+","+a1+","+u2+","+am("ok")+","+u3+"]", toolsA), "X-Agy-Request-Kind", "primary")); r.text != "third" {
			t.Fatalf("t3: %+v", r)
		}

		pts := promptTexts(e)
		if len(pts) != 3 {
			t.Fatalf("prompts %d: %q", len(pts), pts)
		}
		if strings.Contains(pts[1], noToolsNote) {
			t.Errorf("primary must ignore the summary tool heuristic: %q", pts[1])
		}
		if strings.Contains(pts[2], testCompactInitial) || !strings.Contains(pts[2], "third") {
			t.Errorf("t3 should resume and send only the new turn: %q", pts[2])
		}
		if len(e.in("session/new")) != 1 {
			t.Errorf("primary must stay on its conversation, got %d session/new", len(e.in("session/new")))
		}
		if strings.Contains(logs(), "summary request answered") {
			t.Errorf("primary was treated as a summary:\n%s", logs())
		}
		mu.Lock()
		convs := append([]conv(nil), sessions["k"]...)
		mu.Unlock()
		if len(convs) != 1 || len(convs[0].hashes) != 5 {
			t.Errorf("primary should be committed: %+v", convs)
		}
	})

	t.Run("an explicit tool_choice still applies", func(t *testing.T) {
		e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")
		b := `{"stream":true,"tool_choice":"none","messages":[` + um(testCompactInitial) + `],"tools":` + toolsA + `}`
		parseReply(t, postH(e, "n", b, "X-Agy-Request-Kind", "primary"))
		if p := promptTexts(e); len(p) != 1 || !strings.Contains(p[0], noToolsNote) {
			t.Errorf("tool_choice=none must still forbid tools: %q", p)
		}
	})
}

// OpenCode can block on compaction before sending the next primary request.
func TestACPCompactionKindBeforeToolContinuation(t *testing.T) {
	savedCompact := acpCompactTimeout
	acpCompactTimeout = 300 * time.Millisecond
	t.Cleanup(func() { acpCompactTimeout = savedCompact })

	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")
	acpSlots = 1

	u0, a0 := um("MODE:echo <<init>>"), am("init")
	if r := parseReply(t, postH(e, "k", body("["+u0+"]", toolsA))); r.text != "init" {
		t.Fatalf("t0: %+v", r)
	}
	u1 := um("MODE:tool <<alpha|{\"x\":1}>>")
	r1 := parseReply(t, postH(e, "k", body("["+u0+","+a0+","+u1+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 1 {
		t.Fatalf("t1: %+v", r1)
	}

	// The summary history carries the live call and a tool result for it. None of that
	// may reach the parked run, and the request must not kill it.
	compMsgs := "[" + u0 + "," + a0 + "," + u1 + "," + assistantCalls(r1.calls) + "," +
		toolJSON(r1.calls[0].id, "must-not-be-consumed") + "," + um("summarize this") + "]"
	for _, tc := range []struct{ messages, tools, want string }{
		{compMsgs, toolsA, "must-not-be-consumed"},
		// A shorter compaction request can omit the retained tail and tool catalog.
		{"[" + u0 + "," + a0 + "," + um("summarize prefix") + "]", "", "summarize prefix"},
	} {
		sum := parseReply(t, postH(e, "k", body(tc.messages, tc.tools),
			"X-Agy-Request-Kind", "compaction", "X-Agy-Structured-Errors", "1"))
		if sum.finish != "stop" || sum.text == "" || len(sum.calls) != 0 {
			t.Fatalf("compaction blocked before continuation: %s\nlogs:\n%s", sum.raw, logs())
		}
		pts := promptTexts(e)
		last := pts[len(pts)-1]
		if !strings.Contains(last, "MODE:echo <<init>>") || !strings.Contains(last, tc.want) || !strings.Contains(last, noToolsNote) {
			t.Fatalf("missing history or tool restriction: %q", last)
		}
	}

	mu.Lock()
	parked := runsByCall[r1.calls[0].id]
	intact := parked != nil && !parked.done && len(sessions["k"]) == 1 && sessions["k"][0].id == "fake-1"
	mu.Unlock()
	if !intact {
		t.Fatalf("compaction displaced the parked turn:\n%s", logs())
	}

	// The real result still belongs to the original turn.
	r1Res := parseReply(t, postH(e, "k", body("["+u0+","+a0+","+u1+","+assistantCalls(r1.calls)+","+
		toolJSON(r1.calls[0].id, "A-result")+"]", toolsA)))
	if r1Res.finish != "stop" || r1Res.text != "[A-result]" {
		t.Fatalf("the parked turn lost its result: %+v\nlogs:\n%s", r1Res, logs())
	}
	out := logs()
	if strings.Contains(out, "replaced by a newer request") || strings.Contains(out, "still busy") {
		t.Fatalf("compaction killed or timed out the live turn:\n%s", out)
	}
	opened := e.in("session/new")
	if len(opened) != 3 || len(e.in("session/cancel")) != 0 {
		t.Fatalf("new=%d cancel=%d", len(opened), len(e.in("session/cancel")))
	}
	for _, p := range opened[1:] {
		if len(get(p, "mcpServers").([]any)) != 0 {
			t.Fatal("compaction allocated an MCP server")
		}
	}
}

// title and generate run on their own session: they do not commit to the main key,
// nor take over a parked turn.
func TestACPTitleAndGenerateAreIsolated(t *testing.T) {
	t.Run("title does not enter the main conversation", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")

		u1, a1 := um("MODE:echo <<first>>"), am("first")
		if r := parseReply(t, postH(e, "k", body("["+u1+"]", toolsA))); r.text != "first" {
			t.Fatalf("t1: %+v", r)
		}
		if r := parseReply(t, postH(e, "k", body("["+u1+","+a1+","+um("make a title")+"]", toolsA), "X-Agy-Request-Kind", "title")); r.finish != "stop" {
			t.Fatalf("title: %+v", r)
		}
		u2 := um("MODE:echo <<second>>")
		if r := parseReply(t, postH(e, "k", body("["+u1+","+a1+","+u2+"]", toolsA))); r.text != "second" {
			t.Fatalf("t2 after title: %+v", r)
		}
		if n := len(e.in("session/new")); n != 2 {
			t.Fatalf("title should use its own session, got %d session/new", n)
		}
		pts := promptTexts(e)
		if len(pts) != 3 || strings.Contains(pts[2], "make a title") || !strings.Contains(pts[2], "second") {
			t.Fatalf("title leaked into the main conversation: %q", pts)
		}
		if strings.Contains(logs(), "summary request answered") {
			t.Fatalf("title was treated as a summary:\n%s", logs())
		}
	})

	t.Run("generate keeps its tools", func(t *testing.T) {
		e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")
		gBody := body("["+um(testCompactInitial)+"]", toolsA)
		parseReply(t, postH(e, "g", gBody, "X-Agy-Request-Kind", "generate"))
		gpts := promptTexts(e)
		if len(gpts) != 1 || strings.Contains(gpts[0], noToolsNote) {
			t.Fatalf("generate disabled tools: %q", gpts)
		}
		if ns := e.in("session/new"); len(ns) != 1 || len(get(ns[0], "mcpServers").([]any)) != 1 {
			t.Fatalf("generate must keep its tools: %s", stringify(ns))
		}
	})
}

// generate must not kill a turn parked on a tool result, even when the history names it.
func TestACPGenerateDoesNotTakeOverAPendingToolTurn(t *testing.T) {
	savedBusy := acpBusyTimeout
	acpBusyTimeout = 150 * time.Millisecond
	t.Cleanup(func() { acpBusyTimeout = savedBusy })

	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")
	u0, a0 := um("MODE:echo <<init>>"), am("init")
	e.post("k", body("["+u0+"]", toolsA))
	u1 := um("MODE:tool <<alpha|{\"x\":1}>>")
	r1 := parseReply(t, postH(e, "k", body("["+u0+","+a0+","+u1+"]", toolsA)))
	if r1.finish != "tool_calls" {
		t.Fatalf("t1: %+v", r1)
	}

	genMsgs := "[" + u0 + "," + a0 + "," + u1 + "," + assistantCalls(r1.calls) + "," +
		toolJSON(r1.calls[0].id, "not-for-generate") + "," + um(testCompactInitial) + "]"
	if r := parseReply(t, postH(e, "k", body(genMsgs, toolsA), "X-Agy-Request-Kind", "generate")); r.finish != "stop" {
		t.Fatalf("generate: %+v\nlogs:\n%s", r, logs())
	}
	mu.Lock()
	parked := runsByCall[r1.calls[0].id]
	mu.Unlock()
	if parked == nil || parked.done {
		t.Fatalf("generate took over the pending turn: %v\nlogs:\n%s", parked, logs())
	}
	r1Res := parseReply(t, postH(e, "k", body("["+u0+","+a0+","+u1+","+assistantCalls(r1.calls)+","+
		toolJSON(r1.calls[0].id, "A-result")+"]", toolsA)))
	if r1Res.text != "[A-result]" {
		t.Fatalf("the parked turn lost its result: %+v", r1Res)
	}
}

// Structured errors: one sanitized numeric error event, then DONE; no raw upstream text,
// usage or finish chunk. Non-streaming gets the same object with an HTTP status.
func TestACPStructuredErrorsAreSanitized(t *testing.T) {
	t.Run("streaming 400", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)
		r := parseReply(t, postH(e, "k", body("["+um("MODE:apionce")+"]", ""), "X-Agy-Structured-Errors", "1"))
		if strings.Contains(r.raw, "bad schema") || strings.Contains(r.raw, "⚠") || strings.Contains(r.raw, "[agy error") {
			t.Errorf("raw upstream detail escaped: %s", r.raw)
		}
		if strings.Count(r.raw, `"error"`) != 1 || !strings.Contains(r.raw, `"code":400`) ||
			!strings.Contains(r.raw, `"message":"AGY_BRIDGE: `) {
			t.Errorf("structured error event: %s", r.raw)
		}
		if strings.Contains(r.raw, `"finish_reason":"stop"`) || strings.Contains(r.raw, `"usage"`) {
			t.Errorf("stop/usage after an error: %s", r.raw)
		}
		if !strings.HasSuffix(r.raw, "data: [DONE]\n\n") {
			t.Errorf("missing DONE: %s", r.raw)
		}
		if strings.Contains(logs(), "bad schema") {
			t.Errorf("log leaked the upstream message:\n%s", logs())
		}
	})
	t.Run("non-streaming 400", func(t *testing.T) {
		e := startACP(t)
		code, out, _ := do(t, e.ts, "POST", "/v1/chat/completions",
			`{"messages":[`+um("MODE:apionce")+`]}`,
			"X-Agy-Structured-Errors", "1")
		if code != 400 || out != `{"error":{"code":400,"message":"AGY_BRIDGE: upstream rejected the request"}}` {
			t.Errorf("%d %s", code, out)
		}
	})
	t.Run("403 cancels on the first attempt", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)
		r := parseReply(t, postH(e, "k", body("["+um("MODE:apiforbidden")+"]", ""), "X-Agy-Structured-Errors", "1"))
		e.waitLog("EV cancel fake-1")
		if e.count("EV apierr") != 0 || strings.Contains(r.raw, "SECRET_403_DETAIL") || !strings.Contains(r.raw, `"code":403`) {
			t.Errorf("reply %s\nlogs:\n%s", r.raw, logs())
		}
	})
	t.Run("401 non-streaming cancels on the first attempt", func(t *testing.T) {
		e := startACP(t)
		code, out, _ := do(t, e.ts, "POST", "/v1/chat/completions",
			`{"messages":[`+um("MODE:apiauth")+`]}`,
			"X-Agy-Structured-Errors", "1")
		e.waitLog("EV cancel fake-1")
		if code != 401 || strings.Contains(out, "SECRET_401_DETAIL") || !strings.Contains(out, `"message":"AGY_BRIDGE: `) {
			t.Errorf("%d %s", code, out)
		}
	})
	t.Run("429 keeps three attempts and sanitizes", func(t *testing.T) {
		e := startACP(t)
		r := parseReply(t, postH(e, "k", body("["+um("MODE:apierr")+"]", ""), "X-Agy-Structured-Errors", "1"))
		if !strings.Contains(r.raw, `"code":429`) || strings.Contains(r.raw, "Resource has been exhausted") {
			t.Errorf("%s", r.raw)
		}
		e.waitLog("EV cancel fake-1")
		if n := e.count("EV apierr"); n != 3 {
			t.Errorf("attempts %d", n)
		}
	})
	t.Run("recovered 429 returns the answer", func(t *testing.T) {
		e := startACP(t)
		r := parseReply(t, postH(e, "k", body("["+um("MODE:apiretry")+"]", ""), "X-Agy-Structured-Errors", "1"))
		if r.text != "answer" || strings.Contains(r.raw, `"error"`) {
			t.Errorf("%+v", r)
		}
	})
	t.Run("legacy response keeps the detail but the log does not", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)
		r := parseReply(t, postH(e, "k", body("["+um("MODE:apiauth")+"]", "")))
		if !strings.Contains(r.raw, "SECRET_401_DETAIL") {
			t.Errorf("legacy response lost its detail: %s", r.raw)
		}
		if strings.Contains(logs(), "SECRET_401_DETAIL") {
			t.Errorf("legacy log leaked the upstream detail:\n%s", logs())
		}
		if !strings.Contains(logs(), "API error 401 UNAUTHENTICATED") {
			t.Errorf("legacy log should keep code and status:\n%s", logs())
		}
	})
	t.Run("duplicate structured header is not opt-in", func(t *testing.T) {
		e := startACP(t)
		_, out := postRepeated(t, e, "k", `{"messages":[`+um("MODE:apionce")+`]}`, "X-Agy-Structured-Errors", "1", "1")
		if !strings.Contains(out, "bad schema") || strings.Contains(out, "AGY_BRIDGE:") {
			t.Errorf("duplicate header opted in: %s", out)
		}
	})
}

// One content-free metrics line per opted-in ACP turn. Context occupancy and reported
// consumption stay separate, and recovered errors count once.
func TestACPOptInTurnMetrics(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "FAKE_PROMPT_USAGE", "1")
		r := parseReply(t, postH(e, "k", body("["+um("MODE:echo USED:4000 <<abcd>>")+"]", toolsA),
			"X-Agy-Request-Kind", "primary", "X-Agy-Structured-Errors", "1"))
		if r.text != "abcd" {
			t.Fatalf("%+v", r)
		}
		out := logs()
		if n := strings.Count(out, "turn kind=primary"); n != 1 {
			t.Fatalf("metrics lines %d:\n%s", n, out)
		}
		if !strings.Contains(out, "ctx=4000/1048576") || !strings.Contains(out, "in=100 cached=50 out=10 failures=0") {
			t.Errorf("metrics should separate context and reported usage:\n%s", out)
		}
		if strings.Contains(out, "in=150") {
			t.Errorf("cached tokens were added to input:\n%s", out)
		}
	})
	t.Run("recovered failure counts once", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "FAKE_PROMPT_USAGE", "1")
		if r := parseReply(t, postH(e, "k", body("["+um("MODE:apiretry")+"]", ""), "X-Agy-Request-Kind", "primary")); r.text != "answer" {
			t.Fatalf("%+v", r)
		}
		out := logs()
		if n := strings.Count(out, "turn kind=primary"); n != 1 || !strings.Contains(out, "failures=1") {
			t.Errorf("metrics lines %d:\n%s", n, out)
		}
	})
	t.Run("failure counts once", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)
		parseReply(t, postH(e, "k", body("["+um("MODE:apionce")+"]", ""), "X-Agy-Request-Kind", "primary"))
		out := logs()
		if n := strings.Count(out, "turn kind=primary"); n != 1 || !strings.Contains(out, "failures=1") {
			t.Errorf("metrics lines %d:\n%s", n, out)
		}
	})
	t.Run("legacy has no metrics line", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)
		e.post("k", body("["+um("MODE:echo <<x>>")+"]", ""))
		if strings.Contains(logs(), "turn kind=") {
			t.Errorf("legacy turn logged metrics:\n%s", logs())
		}
	})
}

// Duplicate or unknown kinds fall back to the existing heuristics.
func TestACPRequestKindFallback(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")
	u1, a1 := um("MODE:echo <<first>>"), am("first")
	e.post("k", body("["+u1+"]", toolsA))
	// Looks like a summary (auto would not commit), but two header fields are invalid.
	postRepeated(t, e, "k", body("["+u1+","+a1+","+um(testCompactInitial)+"]", toolsA),
		"X-Agy-Request-Kind", "primary", "compaction")
	if !strings.Contains(logs(), "summary request answered") {
		t.Fatalf("duplicate kind did not fall back:\n%s", logs())
	}
	if len(e.in("session/new")) != 1 {
		t.Errorf("fallback should not start another session")
	}
}

func TestRequestKindHeaderParsing(t *testing.T) {
	for _, tc := range []struct {
		name string
		vals []string
		want requestKind
	}{
		{"missing", nil, kindAuto},
		{"primary", []string{"primary"}, kindPrimary},
		{"compaction", []string{"compaction"}, kindCompaction},
		{"title", []string{"title"}, kindTitle},
		{"generate", []string{"generate"}, kindGenerate},
		{"unknown", []string{"summary"}, kindAuto},
		{"empty", []string{""}, kindAuto},
		{"duplicate fields", []string{"primary", "primary"}, kindAuto},
		{"comma list", []string{"primary,primary"}, kindAuto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			for _, v := range tc.vals {
				h.Add("X-Agy-Request-Kind", v)
			}
			if got := requestKindOf(h); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name string
		vals []string
		want bool
	}{
		{"missing", nil, false},
		{"one", []string{"1"}, true},
		{"other value", []string{"yes"}, false},
		{"duplicate", []string{"1", "1"}, false},
	} {
		t.Run("structured/"+tc.name, func(t *testing.T) {
			h := http.Header{}
			for _, v := range tc.vals {
				h.Add("X-Agy-Structured-Errors", v)
			}
			if got := structuredErrorsOn(h); got != tc.want {
				t.Errorf("got %t, want %t", got, tc.want)
			}
		})
	}
}

func TestStructuredErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		in   int
		code int
		msg  string
	}{
		{400, 400, "AGY_BRIDGE: upstream rejected the request"},
		{401, 401, "AGY_BRIDGE: upstream authentication failed"},
		{403, 403, "AGY_BRIDGE: upstream permission denied"},
		{429, 429, "AGY_BRIDGE: upstream rate limit exceeded"},
		{500, 502, "AGY_BRIDGE: upstream request failed"},
		{0, 502, "AGY_BRIDGE: upstream request failed"},
	} {
		t.Run(toStr(tc.in), func(t *testing.T) {
			code, msg := structuredMessage(tc.in)
			if code != tc.code || msg != tc.msg {
				t.Errorf("got %d %q", code, msg)
			}
			if !strings.HasPrefix(msg, "AGY_BRIDGE: ") || strings.Contains(msg, "secret") {
				t.Errorf("unsafe message %q", msg)
			}
		})
	}
}

// A 401/403 while the context is loading cancels on the first attempt too.
func TestACPStructuredAuthErrorWhilePriming(t *testing.T) {
	e := startACP(t)
	promptMaxFor(t, 300)
	msgs := um("MODE:apiforbidden "+strings.Repeat("filler line of some length\n\n", 20)) + "," + um("MODE:echo <<never>>")
	raw := postH(e, "k", body("["+msgs+"]", ""), "X-Agy-Structured-Errors", "1")
	if !strings.Contains(raw, `"code":403`) || strings.Contains(raw, "SECRET_403_DETAIL") || strings.Contains(raw, "never") {
		t.Errorf("reply %s", raw)
	}
	e.waitLog("EV cancel fake-1")
	if n := len(e.in("session/prompt")); n != 1 {
		t.Errorf("priming should stop after one prompt, got %d", n)
	}
}

func sseError(t *testing.T, raw string) obj {
	t.Helper()
	for _, line := range strings.Split(raw, "\n") {
		if !strings.HasPrefix(line, "data: {") {
			continue
		}
		j := mustParse(t, line[6:])
		if e := get(j, "error"); truthy(e) {
			o, _ := e.(obj)
			return o
		}
	}
	t.Fatalf("no error event in %s", raw)
	return nil
}

func bodyError(t *testing.T, raw string) obj {
	t.Helper()
	j, ok := mustParse(t, raw).(obj)
	if !ok {
		t.Fatalf("not a JSON object: %s", raw)
	}
	o, _ := get(j, "error").(obj)
	if o == nil {
		t.Fatalf("no error object: %s", raw)
	}
	return o
}

func errInt(e obj, k string) int { return int(num0(get(e, k))) }

// A warning split across chunks, including a diagnostic after the complete line or a
// partial next line, cancels on the first 401/403 instead of releasing the text.
func TestACPFragmentedAuthWarningCancelsImmediately(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    string
		priming bool
	}{
		{"same line diagnostic", "apiauthfrag", false},
		{"partial next line", "apiauthsplit", false},
		{"priming same line diagnostic", "apiauthfrag", true},
		{"priming partial next line", "apiauthsplit", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := startACP(t)
			var msgs string
			if tc.priming {
				promptMaxFor(t, 300)
				msgs = um("MODE:"+tc.mode+" "+strings.Repeat("filler line of some length\n\n", 20)) + "," + um("MODE:echo <<never>>")
			} else {
				msgs = um("MODE:" + tc.mode)
			}
			raw := postH(e, "k", body("["+msgs+"]", ""), "X-Agy-Structured-Errors", "1")
			eobj := sseError(t, raw)
			if code := errInt(eobj, "code"); code != 403 {
				t.Fatalf("code=%d, want 403; raw:\n%s", code, raw)
			}
			for _, secret := range []string{"SECRET_403_DETAIL", "PARTIAL_403_DIAG", strings.Repeat("S", 20)} {
				if strings.Contains(raw, secret) {
					t.Errorf("diagnostic leaked: %q\n%s", secret, raw)
				}
			}
			e.waitLog("EV cancel fake-1")
			if n := len(e.in("session/prompt")); n != 1 {
				t.Errorf("auth warning should stop after one prompt, got %d", n)
			}
		})
	}
}

// The status of a recognized API warning wins over an RPC error that follows it.
func TestACPAPIWarningStatusSurvivesRPCError(t *testing.T) {
	for _, priming := range []bool{false, true} {
		name := "normal"
		if priming {
			name = "priming"
		}
		t.Run(name, func(t *testing.T) {
			logs := captureLog(t)
			e := startACP(t)
			var msgs string
			if priming {
				promptMaxFor(t, 300)
				msgs = um("MODE:apirpcfail "+strings.Repeat("filler line of some length\n\n", 20)) + "," + um("MODE:echo <<never>>")
			} else {
				msgs = um("MODE:apirpcfail")
			}
			raw := postH(e, "k", body("["+msgs+"]", ""), "X-Agy-Structured-Errors", "1")
			eobj := sseError(t, raw)
			if code := errInt(eobj, "code"); code != 429 {
				t.Fatalf("code=%d, want 429; raw:\n%s", code, raw)
			}
			if msg := toStr(get(eobj, "message")); msg != "AGY_BRIDGE: upstream rate limit exceeded" {
				t.Errorf("message %q", msg)
			}
			for _, secret := range []string{"SECRET_API_DETAIL", "SECRET_RPC_DETAIL"} {
				if strings.Contains(raw, secret) || strings.Contains(logs(), secret) {
					t.Errorf("%s leaked\nraw:\n%s\nlogs:\n%s", secret, raw, logs())
				}
			}
			if !strings.Contains(logs(), "API error 429 RESOURCE_EXHAUSTED") {
				t.Errorf("recognized status missing from logs:\n%s", logs())
			}
		})
	}
}

// Arbitrary RPC text cannot choose the structured code, and it must not reach the logs.
func TestACPRPCErrorCannotForgeCodeOrLogDetail(t *testing.T) {
	t.Run("streaming", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)
		raw := postH(e, "k", body("["+um("MODE:rpcfailforge")+"]", ""), "X-Agy-Structured-Errors", "1")
		eobj := sseError(t, raw)
		if code := errInt(eobj, "code"); code != 502 {
			t.Fatalf("RPC text forged code=%d, want 502; raw:\n%s", code, raw)
		}
		if strings.Contains(raw, "SECRET_RPC_DETAIL") || strings.Contains(logs(), "SECRET_RPC_DETAIL") {
			t.Errorf("RPC detail leaked\nraw:\n%s\nlogs:\n%s", raw, logs())
		}
	})
	t.Run("non-streaming", func(t *testing.T) {
		e := startACP(t)
		code, out, _ := do(t, e.ts, "POST", "/v1/chat/completions",
			`{"messages":[`+um("MODE:rpcfailforge")+`]}`,
			"X-Agy-Structured-Errors", "1")
		if code != 502 {
			t.Errorf("status %d, want 502: %s", code, out)
		}
		eobj := bodyError(t, out)
		if c := errInt(eobj, "code"); c != 502 || strings.Contains(out, "SECRET_RPC_DETAIL") {
			t.Errorf("RPC text forged code=%d: %s", c, out)
		}
	})
	t.Run("priming logs", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)
		promptMaxFor(t, 300)
		msgs := um("MODE:rpcfail "+strings.Repeat("filler line of some length\n\n", 20)) + "," + um("MODE:echo <<never>>")
		raw := postH(e, "k", body("["+msgs+"]", ""), "X-Agy-Structured-Errors", "1")
		eobj := sseError(t, raw)
		if code := errInt(eobj, "code"); code != 502 || strings.Contains(logs(), "SECRET_RPC_DETAIL") {
			t.Errorf("code=%d raw:\n%s\nlogs:\n%s", code, raw, logs())
		}
	})
}

// A recovered 429 split into chunks counts one failure, not one per chunk.
func TestACPFragmentedRecovered429CountsOnce(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "FAKE_PROMPT_USAGE", "1")
	r := parseReply(t, postH(e, "k", body("["+um("MODE:apiretryfrag")+"]", ""),
		"X-Agy-Request-Kind", "primary", "X-Agy-Structured-Errors", "1"))
	if r.text != "answer" || strings.Contains(r.raw, "⚠") || strings.Contains(r.raw, "Resource has been exhausted") {
		t.Fatalf("recovered reply: %+v", r)
	}
	out := logs()
	if n := strings.Count(out, "turn kind=primary"); n != 1 || !strings.Contains(out, "failures=1") {
		t.Errorf("metrics lines %d:\n%s", n, out)
	}
}

// OpenCode 2.5.1 retries streaming generate turns on 429/502 but not 424. For those two
// cases only, the error keeps its bridge code and exposes 424 to the client.
func TestACPGenerateStructuredErrorsUse424(t *testing.T) {
	t.Run("streaming 429", func(t *testing.T) {
		e := startACP(t)
		raw := postH(e, "g", body("["+um("MODE:apierr")+"]", ""),
			"X-Agy-Request-Kind", "generate", "X-Agy-Structured-Errors", "1")
		eobj := sseError(t, raw)
		if code, bridge := errInt(eobj, "code"), errInt(eobj, "bridge_code"); code != 424 || bridge != 429 {
			t.Fatalf("code=%d bridge_code=%d; raw:\n%s", code, bridge, raw)
		}
		if msg := toStr(get(eobj, "message")); msg != "AGY_BRIDGE: upstream rejected the request (429)" {
			t.Errorf("message %q", msg)
		}
	})
	t.Run("streaming 502", func(t *testing.T) {
		e := startACP(t)
		raw := postH(e, "g", body("["+um("MODE:rpcfail")+"]", ""),
			"X-Agy-Request-Kind", "generate", "X-Agy-Structured-Errors", "1")
		eobj := sseError(t, raw)
		if code, bridge := errInt(eobj, "code"), errInt(eobj, "bridge_code"); code != 424 || bridge != 502 {
			t.Fatalf("code=%d bridge_code=%d; raw:\n%s", code, bridge, raw)
		}
		if msg := toStr(get(eobj, "message")); msg != "AGY_BRIDGE: upstream request failed" {
			t.Errorf("message %q", msg)
		}
		if strings.Contains(raw, "SECRET_RPC_DETAIL") {
			t.Errorf("detail leaked: %s", raw)
		}
	})
	t.Run("non-streaming 429 unchanged", func(t *testing.T) {
		e := startACP(t)
		code, out, _ := do(t, e.ts, "POST", "/v1/chat/completions",
			`{"stream":false,"messages":[`+um("MODE:apierr")+`]}`,
			"X-Agy-Request-Kind", "generate", "X-Agy-Structured-Errors", "1")
		if code != 429 {
			t.Errorf("status %d, want 429: %s", code, out)
		}
		eobj := bodyError(t, out)
		if c, bridge := errInt(eobj, "code"), errInt(eobj, "bridge_code"); c != 429 || bridge != 0 {
			t.Errorf("code=%d bridge_code=%d: %s", c, bridge, out)
		}
	})
	t.Run("primary 429 unchanged", func(t *testing.T) {
		e := startACP(t)
		raw := postH(e, "k", body("["+um("MODE:apierr")+"]", ""),
			"X-Agy-Request-Kind", "primary", "X-Agy-Structured-Errors", "1")
		eobj := sseError(t, raw)
		if code, bridge := errInt(eobj, "code"), errInt(eobj, "bridge_code"); code != 429 || bridge != 0 {
			t.Errorf("code=%d bridge_code=%d: %s", code, bridge, raw)
		}
	})
	t.Run("generate 400 unchanged", func(t *testing.T) {
		e := startACP(t)
		raw := postH(e, "g", body("["+um("MODE:apionce")+"]", ""),
			"X-Agy-Request-Kind", "generate", "X-Agy-Structured-Errors", "1")
		eobj := sseError(t, raw)
		if code, bridge := errInt(eobj, "code"), errInt(eobj, "bridge_code"); code != 400 || bridge != 0 {
			t.Errorf("code=%d bridge_code=%d: %s", code, bridge, raw)
		}
	})
	t.Run("generate 403 unchanged", func(t *testing.T) {
		e := startACP(t)
		raw := postH(e, "g", body("["+um("MODE:apiforbidden")+"]", ""),
			"X-Agy-Request-Kind", "generate", "X-Agy-Structured-Errors", "1")
		eobj := sseError(t, raw)
		if code, bridge := errInt(eobj, "code"), errInt(eobj, "bridge_code"); code != 403 || bridge != 0 {
			t.Errorf("code=%d bridge_code=%d: %s", code, bridge, raw)
		}
	})
}

// After assistant text and a tool call, the continuation is a new response. An opt-in
// structured continuation must re-arm API warning detection instead of treating the
// next 403 as more assistant content.
func TestACPStructuredAuthWarningAfterToolContinuation(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	u := um("MODE:texttoolauth")
	hdr := []string{"X-Agy-Request-Kind", "primary", "X-Agy-Structured-Errors", "1"}

	r1 := parseReply(t, postH(e, "k", body("["+u+"]", toolsA), hdr...))
	if r1.text != "before-tool" || r1.finish != "tool_calls" || len(r1.calls) != 1 {
		t.Fatalf("first response lost its text or call: %+v", r1)
	}
	r2 := parseReply(t, postH(e, "k", body("["+u+","+assistantCalls(r1.calls)+","+
		toolJSON(r1.calls[0].id, "A-result")+"]", toolsA), hdr...))
	eobj := sseError(t, r2.raw)
	if code := errInt(eobj, "code"); code != 403 {
		t.Fatalf("continuation warning became text; code=%d raw:\n%s", code, r2.raw)
	}
	if msg := toStr(get(eobj, "message")); msg != "AGY_BRIDGE: upstream permission denied" {
		t.Errorf("message %q", msg)
	}
	if strings.Contains(r2.raw, "SECRET_AFTER_TOOL") || strings.Contains(r2.raw, "⚠") {
		t.Errorf("continuation leaked the warning:\n%s", r2.raw)
	}
	if strings.Contains(r2.raw, `"finish_reason":"stop"`) {
		t.Errorf("continuation ended with stop after an error:\n%s", r2.raw)
	}
	e.waitLog("EV cancel fake-1")
	waitLogSub(t, logs, "failures=1")
	if strings.Contains(logs(), "failures=2") {
		t.Errorf("the same 403 was counted twice:\n%s", logs())
	}
}
