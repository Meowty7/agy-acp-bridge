package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func captureLog(t *testing.T) func() string {
	t.Helper()
	var b strings.Builder
	logMu.Lock()
	saved := logOut
	logOut = &b
	logMu.Unlock()
	t.Cleanup(func() { logMu.Lock(); logOut = saved; logMu.Unlock() })
	return func() string { logMu.Lock(); defer logMu.Unlock(); return b.String() }
}

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	withToken(t, "tok")
	srv := newServer()
	ts := httptest.NewUnstartedServer(srv.Handler)
	ts.Config.ConnContext = srv.ConnContext
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
}

// do sends a request with a valid token and JSON content type unless the headers say otherwise.
func do(t *testing.T, ts *httptest.Server, method, path, body string, hdr ...string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer tok")
	}
	for i := 0; i < len(hdr); i += 2 {
		if hdr[i+1] == "-" {
			req.Header.Del(hdr[i])
		} else {
			req.Header.Set(hdr[i], hdr[i+1])
		}
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestRoutesAndRefusals(t *testing.T) {
	logs := captureLog(t)
	ts := testServer(t)
	code, body, h := do(t, ts, "GET", "/health", "")
	if code != 200 || body != `{"ok":true}` || h.Get("Content-Type") != "application/json" || h.Get("Content-Length") != "11" {
		t.Errorf("health: %d %q %v", code, body, h)
	}
	// The list is the Node version's plus the models agy has added since (Neon).
	nodePart := strings.TrimSuffix(loadExpected(t).ModelsBody, "]}")
	code, body, _ = do(t, ts, "GET", "/v1/models", "")
	if code != 200 || !strings.HasPrefix(body, nodePart) || !strings.HasSuffix(body, "]}") {
		t.Errorf("models: %d %q", code, body)
	}
	for _, id := range []string{"gemini-4-neon-low", "gemini-4-neon-medium", "gemini-4-neon-high", "gemini-4-neon-xhigh", "gemini-pro-orchestrator-neon"} {
		if !strings.Contains(body, `{"id":"`+id+`",`) {
			t.Errorf("%s is missing from /v1/models", id)
		}
	}
	const notFound = `{"error":{"message":"not found"}}`
	for _, c := range [][3]string{{"GET", "/nope", ""}, {"PUT", "/mcp", "{}"}, {"POST", "/nope", "{}"}, {"GET", "/v1/chat/completions", ""}, {"GET", "/v1/../health/", ""}} {
		if code, body, _ := do(t, ts, c[0], c[1], c[2]); code != 404 || body != notFound {
			t.Errorf("%s %s: %d %q", c[0], c[1], code, body)
		}
	}
	for _, c := range []struct {
		hdr  []string
		code int
		msg  string
	}{
		{[]string{"Authorization", "-"}, 401, "missing or wrong bearer token"},
		{[]string{"Authorization", "Bearer nope"}, 401, "missing or wrong bearer token"},
		{[]string{"Origin", "http://evil.example"}, 403, "requests from a browser origin are not allowed"},
		{[]string{"Content-Type", "text/plain"}, 415, "content-type must be application/json"},
	} {
		code, body, _ := do(t, ts, "POST", "/v1/chat/completions", `{"messages":[]}`, c.hdr...)
		if code != c.code || body != `{"error":{"message":"`+c.msg+`"}}` {
			t.Errorf("%v: %d %q", c.hdr, code, body)
		}
	}
	do(t, ts, "POST", "//mcp", "{}", "Authorization", "-")
	do(t, ts, "POST", "/a/../mcp", "{}", "Origin", "x")
	want := "refused POST /v1/chat/completions: missing or wrong bearer token\n" +
		"refused POST /v1/chat/completions: missing or wrong bearer token\n" +
		"refused POST /v1/chat/completions: requests from a browser origin are not allowed\n" +
		"refused POST /v1/chat/completions: content-type must be application/json\n" +
		"refused POST /: missing or wrong bearer token\n" +
		"refused POST /mcp: requests from a browser origin are not allowed\n"
	if logs() != want {
		t.Errorf("log:\n got %q\nwant %q", logs(), want)
	}
}

func TestRequestValidation(t *testing.T) {
	ts := testServer(t)
	for _, c := range []struct{ path, body, want string }{
		{"/v1/chat/completions", `{nope`, `{"error":{"message":"invalid JSON"}}`},
		{"/v1/chat/completions", ``, `{"error":{"message":"invalid JSON"}}`},
		{"/v1/chat/completions", `{}`, `{"error":{"message":"messages required"}}`},
		{"/v1/chat/completions", `{"messages":[]}`, `{"error":{"message":"messages required"}}`},
		{"/v1/chat/completions", `{"messages":"x"}`, `{"error":{"message":"messages required"}}`},
		{"/v1/chat/completions", `[]`, `{"error":{"message":"messages required"}}`},
		{"/v1/chat/completions", `5`, `{"error":{"message":"messages required"}}`},
		{"/mcp", `{x`, `{"error":"bad json"}`},
	} {
		if code, body, _ := do(t, ts, "POST", c.path, c.body); code != 400 || body != c.want {
			t.Errorf("%s %q: %d %q", c.path, c.body, code, body)
		}
	}
}

// Bodies as proxy.mjs answers them (captured from a running instance).
func TestMCPEnvelopes(t *testing.T) {
	ts := testServer(t)
	for _, c := range []struct{ name, body, want string }{
		{"initialize", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
			`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"opencode","version":"1.0.0"}}}`},
		{"initialize without a version", `{"jsonrpc":"2.0","id":"a","method":"initialize"}`,
			`{"jsonrpc":"2.0","id":"a","result":{"protocolVersion":"2025-03-26","capabilities":{"tools":{}},"serverInfo":{"name":"opencode","version":"1.0.0"}}}`},
		{"ping", `{"jsonrpc":"2.0","id":2,"method":"ping"}`, `{"jsonrpc":"2.0","id":2,"result":{}}`},
		{"null id is not a notification", `{"id":null,"method":"ping"}`, `{"jsonrpc":"2.0","id":null,"result":{}}`},
		{"unknown method", `{"jsonrpc":"2.0","id":5,"method":"resources/list"}`, `{"jsonrpc":"2.0","id":5,"error":{"code":-32601,"message":"method not found"}}`},
		{"no method", `{"id":5}`, `{"jsonrpc":"2.0","id":5,"error":{"code":-32601,"message":"method not found"}}`},
		{"tools/list without a run", `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`, `{"jsonrpc":"2.0","id":3,"result":{"tools":[]}}`},
		{"tools/call without a run", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"x"}}`,
			`{"jsonrpc":"2.0","id":4,"result":{"isError":true,"content":[{"type":"text","text":"no OpenCode tools in this run"}]}}`},
	} {
		if code, body, _ := do(t, ts, "POST", "/mcp", c.body); code != 200 || body != c.want {
			t.Errorf("%s:\n got %d %s\nwant %s", c.name, code, body, c.want)
		}
	}
	// anything without an id is a notification; Node answers 202 with an empty chunked body
	for _, body := range []string{`{"jsonrpc":"2.0","method":"notifications/initialized"}`, `"x"`, `5`, `[]`} {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer tok")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 202 || len(b) != 0 || len(resp.TransferEncoding) != 1 || resp.TransferEncoding[0] != "chunked" {
			t.Errorf("%s: %d %q %v", body, resp.StatusCode, b, resp.TransferEncoding)
		}
	}
}

// With no pid match for the connection, /mcp uses the most recent tool-using run. Expected
// body from proxy.mjs with AGY_PROXY_DESC_MAX=40: descriptions cut (in UTF-16 units) except
// `execute`, schemas passed through with JS key order, missing ones defaulted.
func TestToolsListCapsDescriptionsExceptExecute(t *testing.T) {
	saved := descMax
	defer func() { descMax = saved }()
	descMax = 40
	ts := testServer(t)
	tools := mustParse(t, `[
	 {"name":"read","description":"read a file","parameters":{"type":"object","properties":{"path":{"type":"string"}}}},
	 {"name":"execute","description":"`+strings.Repeat("E", 100)+`"},
	 {"name":"foo","description":"`+strings.Repeat("F", 100)+`","parameters":{"z":1,"2":"two","a":{"1":1,"b":2}}},
	 {"name":"bar","description":"`+strings.Repeat("é😀", 30)+`"},
	 {"name":"nodesc"}]`).([]any)
	r, _ := newTestRun()
	r.tools = tools
	mu.Lock()
	mcpRun = r
	mu.Unlock()
	defer func() { mu.Lock(); r.kill(""); mcpRun = nil; mu.Unlock() }()

	want := `{"jsonrpc":"2.0","id":3,"result":{"tools":[` +
		`{"name":"read","description":"read a file","inputSchema":{"type":"object","properties":{"path":{"type":"string"}}}},` +
		`{"name":"execute","description":"` + strings.Repeat("E", 100) + `","inputSchema":{"type":"object","properties":{}}},` +
		`{"name":"foo","description":"` + strings.Repeat("F", 40) + `","inputSchema":{"2":"two","z":1,"a":{"1":1,"b":2}}},` +
		`{"name":"bar","description":"` + strings.Repeat("é😀", 13) + `é","inputSchema":{"type":"object","properties":{}}},` +
		`{"name":"nodesc","description":"","inputSchema":{"type":"object","properties":{}}},` +
		`{"name":"wait_result","description":"Waits for the result of an earlier tool call that answered \"Still running\". Pass the id from that answer.","inputSchema":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}}]}}`
	if code, body, _ := do(t, ts, "POST", "/mcp", `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`); code != 200 || body != want {
		t.Errorf("\n got %d %s\nwant %s", code, body, want)
	}
}

func TestSavedOutputReadIsAnsweredWithoutBridging(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "c", ".system_generated", "steps", "1", "output.txt")
	os.MkdirAll(filepath.Dir(file), 0o755)
	os.WriteFile(file, []byte("a\n"), 0o644)
	saved := brainDir
	defer func() { brainDir = saved }()
	brainDir = dir
	ts := testServer(t)
	r, s := newTestRun()
	r.tools = []any{obj{{"name", "read"}}}
	mu.Lock()
	mcpRun = r
	mu.Unlock()
	defer func() { mu.Lock(); r.kill(""); mcpRun = nil; mu.Unlock() }()
	code, body, _ := do(t, ts, "POST", "/mcp", `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"read","arguments":{"path":"`+file+`"}}}`)
	want := `{"jsonrpc":"2.0","id":9,"result":{"content":[{"type":"text","text":"1: a\n[lines 1-1 of 1]"}],"isError":false}}`
	if code != 200 || body != want {
		t.Errorf("%d %s", code, body)
	}
	time.Sleep(callBatch + 100*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(r.queued) != 0 || strings.Contains(strings.Join(s.chunks, ""), "tool_calls") || r.readStreak != 0 {
		t.Errorf("the read was bridged or counted: queued=%d streak=%d", len(r.queued), r.readStreak)
	}
}

// Many /mcp calls in flight while another goroutine answers them: every caller must get
// the result that belongs to it (and the race detector must stay quiet).
func TestParallelToolCallsGetTheirOwnResults(t *testing.T) {
	ts := testServer(t)
	cur, _ := newTestRun()
	cur.tools = []any{obj{{"name", "alpha"}}}
	s := cur.sink
	mu.Lock()
	mcpRun = cur
	mu.Unlock()
	defer func() { mu.Lock(); cur.kill(""); mcpRun = nil; mu.Unlock() }()

	const n = 30
	var wg sync.WaitGroup
	got := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, got[i], _ = do(t, ts, "POST", "/mcp", `{"jsonrpc":"2.0","id":`+strconv.Itoa(i)+`,"method":"tools/call","params":{"name":"alpha","arguments":{"i":`+strconv.Itoa(i)+`}}}`)
		}(i)
	}
	for handled := 0; handled < n; {
		waitFor(t, "a response carrying tool calls", func() bool { return s.ended })
		var results []any
		mu.Lock()
		for _, line := range strings.Split(strings.Join(s.chunks, ""), "\n") {
			if !strings.HasPrefix(line, "data: {") {
				continue
			}
			for _, c := range mustParse(t, line[6:]).(obj).get("choices").([]any)[0].(obj).get("delta").(obj).getList("tool_calls") {
				id := toStr(get(c, "id"))
				i := toStr(get(mustParse(t, toStr(get(get(c, "function"), "arguments"))), "i"))
				results = append(results, toolMsg(id, "res-"+i))
				handled++
			}
		}
		next := newSink(true, "id", 1, "m")
		cur.resume(results, next, nil)
		s = next
		mu.Unlock()
	}
	wg.Wait()
	for i, body := range got {
		want := `{"jsonrpc":"2.0","id":` + strconv.Itoa(i) + `,"result":{"content":[{"type":"text","text":"res-` + strconv.Itoa(i) + `"}]}}`
		if body != want {
			t.Errorf("caller %d got %s", i, body)
		}
	}
}

func (o obj) get(k string) any { return get(o, k) }
func (o obj) getList(k string) []any {
	l, _ := get(o, k).([]any)
	return l
}

func chatBody(stream bool, msgs string) string {
	return `{"stream":` + strconv.FormatBool(stream) + `,"messages":` + msgs + `}`
}

// A whole conversation through the handlers with a stand-in agy: first turn replayed in
// full, later turns resumed with only the new messages. Prompts and log lines as proxy.mjs
// produced them for the same requests.
func TestSessionsResumeThroughTheHandlers(t *testing.T) {
	logs := captureLog(t)
	stub := useStubAgy(t, "resume-ok")
	sessions, sessionOrder = map[string][]conv{}, nil
	savedCaveman := caveman
	defer func() { caveman = savedCaveman }()
	caveman = ""
	ts := testServer(t)

	turn := func(msgs string, stream bool) string {
		_, body, _ := do(t, ts, "POST", "/v1/chat/completions", chatBody(stream, msgs), "X-Opencode-Session-Id", "k")
		return body
	}
	s1, s2 := `{"role":"system","content":"S1"}`, `{"role":"system","content":"S2"}`
	u1, a1, u2, a2, u3 := `{"role":"user","content":"u1"}`, `{"role":"assistant","content":"a1"}`, `{"role":"user","content":"u2"}`, `{"role":"assistant","content":"a2"}`, `{"role":"user","content":"u3"}`

	body := turn(`[`+s1+`,`+u1+`]`, false)
	if !strings.Contains(body, `"content":"full replay"`) || !strings.Contains(body, `"model":"gemini-4-neon-medium"`) {
		t.Errorf("first turn: %s", body)
	}
	if body = turn(`[`+s1+`,`+u1+`,`+a1+`,`+u2+`]`, true); !strings.Contains(body, `"content":"resumed"`) || !strings.HasSuffix(body, "data: [DONE]\n\n") {
		t.Errorf("second turn: %s", body)
	}
	turn(`[`+s2+`,`+u1+`,`+a1+`,`+u2+`,`+a2+`,`+u3+`]`, false)

	const latest = "The latest user message replaces any earlier plan, style or format in this conversation. Follow it."
	args := " --print= --input-format stream-json --output-format stream-json --dangerously-skip-permissions"
	want := "ARGS: --model gemini-4-neon-medium" + args + "\nCWD: /tmp\nSTDIN: {\"event\":\"user\",\"message\":{\"content\":\"System: S1\\n\\nUser: u1\"}}\n" +
		"ARGS: --model gemini-4-neon-medium --conversation conv-new" + args + "\nCWD: /tmp\nSTDIN: {\"event\":\"user\",\"message\":{\"content\":\"" + latest + "\\n\\nUser: u2\"}}\n" +
		"ARGS: --model gemini-4-neon-medium --conversation conv-new" + args + "\nCWD: /tmp\nSTDIN: {\"event\":\"user\",\"message\":{\"content\":\"System (updated instructions, replace the earlier ones): S2\\n\\n" + latest + "\\n\\nUser: u3\"}}\n"
	if got := stub(); got != want {
		t.Errorf("agy invocations:\n got %q\nwant %q", got, want)
	}
	if got, want := logs(), "resume k conv=conv-new send=1/3\nresume k conv=conv-new send=1/5\n"; got != want {
		t.Errorf("log:\n got %q\nwant %q", got, want)
	}
}

func TestResultUsageIsLoggedFromTheResultEvent(t *testing.T) {
	logs := captureLog(t)
	r, _ := newTestRun()
	r.opts.model = "gemini-4-argon-medium"
	mu.Lock()
	r.lastUsage = mustParse(t, usageLast)
	r.finish("", mustParse(t, usageResult)) // no total_tokens: Node prints "undefined"
	mu.Unlock()
	if got, want := logs(), "usage gemini-4-argon-medium in=7 out=8 cached=9 total=undefined\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestAbandonedRunIsKilledAndLogged(t *testing.T) {
	logs := captureLog(t)
	r, _ := newTestRun()
	r.pid = 4242
	p := &parked{id: "stale1", reply: make(chan obj, 1)}
	mu.Lock()
	r.awaiting = []*parked{p}
	runsByCall["stale1"] = r
	mu.Unlock()
	useStubAgy(t, "")
	sessions, sessionOrder = map[string][]conv{}, nil
	ts := testServer(t)
	// the tool message is not trailing, so no run is waiting for it: the abandoned run is killed
	msgs := `[{"role":"user","content":"x"},{"role":"assistant","content":"","tool_calls":[{"id":"stale1","function":{"name":"f"}}]},{"role":"tool","tool_call_id":"stale1","content":"r"},{"role":"user","content":"again"}]`
	do(t, ts, "POST", "/v1/chat/completions", chatBody(false, msgs))
	if !isDone(r) {
		t.Error("abandoned run still alive")
	}
	mu.Lock()
	_, parkedStill := runsByCall["stale1"]
	mu.Unlock()
	if parkedStill || !strings.Contains(logs(), "killing abandoned run 4242\n") {
		t.Errorf("parked=%v log=%q", parkedStill, logs())
	}
}

// fireChat sends a chat request in the background; the returned func hangs up.
func fireChat(ts *httptest.Server, body string) (hangUp func()) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "POST", ts.URL+"/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer tok")
		if resp, err := ts.Client().Do(req); err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
	return cancel
}

// Only streaming requests carry tools, and only `function` entries with a name count.
func TestToolsComeFromStreamingRequestsOnly(t *testing.T) {
	log := useStubAgy(t, "hang")
	ts := testServer(t)
	names := func() (n []string, ok bool) {
		mu.Lock()
		defer mu.Unlock()
		if mcpRun == nil {
			return nil, false
		}
		for _, tl := range mcpRun.tools {
			n = append(n, toStr(get(tl, "name")))
		}
		return n, true
	}
	tools := `[{"type":"function","function":{"name":"a"}},{"type":"x","function":{"name":"b"}},{"type":"function","function":{}},5,{"type":"function","function":{"name":"c"}}]`
	body := `{"messages":[{"role":"user","content":"x"}],"tools":` + tools

	hangUp := fireChat(ts, body+`,"stream":false}`)
	waitFor(t, "the non-streaming run", func() bool { return len(runsByPid) == 1 })
	if n, ok := names(); ok {
		t.Errorf("a non-streaming request registered tools %v", n)
	}
	hangUp() // the run dies with its response
	waitFor(t, "the process to exit", func() bool { return len(runsByPid) == 0 })

	hangUp = fireChat(ts, body+`,"stream":true}`)
	defer func() {
		hangUp()
		waitFor(t, "the process to exit", func() bool { return len(runsByPid) == 0 })
	}()
	waitFor(t, "the streaming run", func() bool { return mcpRun != nil })
	if n, _ := names(); strings.Join(n, ",") != "a,c" {
		t.Errorf("tools %v, want [a c]", n)
	}
	// the tool policy is part of the first prompt when there are tools
	waitFor(t, "the tool policy in the prompt that reaches the stand-in agy", func() bool { return strings.Contains(log(), "System: These are your tools for this session") })
}

// Hanging up mid-response stops the agy that was producing it.
func TestClientDisconnectMidResponseStopsTheRun(t *testing.T) {
	useStubAgy(t, "hang")
	ts := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", ts.URL+"/v1/chat/completions", strings.NewReader(chatBody(true, `[{"role":"user","content":"x"}]`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	first := make([]byte, 64)
	resp.Body.Read(first) // the role chunk is sent at once, before agy says anything
	if !strings.HasPrefix(string(first), "data: {") {
		t.Errorf("first bytes %q", first)
	}
	var run *run
	waitFor(t, "the run", func() bool {
		for _, r := range runsByPid {
			run = r
		}
		return run != nil
	})
	cancel()
	waitFor(t, "the run to be stopped", func() bool { return run.done })
	waitFor(t, "the process to exit", func() bool { return len(runsByPid) == 0 })
}
