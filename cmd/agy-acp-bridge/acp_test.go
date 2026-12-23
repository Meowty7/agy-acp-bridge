package main

// Tests of the ACP backend against the fake `agy acp` of fakeagy_test.go, through the real
// HTTP handlers and the real mcp-stdio relay.

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type acpEnv struct {
	mcp   string // stands in for ~/.gemini/antigravity-cli/mcp
	t     *testing.T
	ts    *httptest.Server
	log   string
	ssLog string
}

const (
	toolsA    = `[{"type":"function","function":{"name":"alpha","description":"d","parameters":{"type":"object","properties":{"x":{"type":"number"}}}}}]`
	toolsRead = `[{"type":"function","function":{"name":"read","description":"d","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}}]`
)

func um(s string) string { return `{"role":"user","content":` + stringify(s) + `}` }
func am(s string) string { return `{"role":"assistant","content":` + stringify(s) + `}` }

// startACP runs the ACP backend in front of the fake agy (and a stand-in `ss` that records
// being run: the ACP backend must never need it). env is more FAKE_* settings.
func startACP(t *testing.T, env ...string) *acpEnv {
	t.Helper()
	dir := t.TempDir()
	exe, _ := os.Executable()
	e := &acpEnv{t: t, log: filepath.Join(dir, "log"), ssLog: filepath.Join(dir, "ss.log")}
	os.WriteFile(filepath.Join(dir, "agy"), []byte("#!/bin/sh\nFAKE_AGY=1 exec '"+exe+"' acp \"$@\"\n"), 0o755)
	os.WriteFile(filepath.Join(dir, "ss"), []byte("#!/bin/sh\necho called >> '"+e.ssLog+"'\n"), 0o755)
	os.Mkdir(filepath.Join(dir, "state"), 0o755)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_LOG", e.log)
	t.Setenv("FAKE_STATE", filepath.Join(dir, "state"))
	t.Setenv("AGY_PROXY_ACP_LEAN", "0")
	for i := 0; i+1 < len(env); i += 2 {
		t.Setenv(env[i], env[i+1])
	}
	mu.Lock()
	sessions, sessionOrder = map[string][]conv{}, nil
	clearSysCache()
	mu.Unlock()
	savedCwd, savedBrain, savedMcp, savedSlots, savedTTL := acpCwd, brainDir, agyMcpDir, acpSlots, runTTL
	acpMode, acpCwd = true, filepath.Join(dir, "cwd")
	e.mcp = filepath.Join(dir, "mcp")
	os.Mkdir(e.mcp, 0o755)
	agyMcpDir = e.mcp
	t.Setenv("FAKE_MCP_DIR", e.mcp)
	t.Cleanup(func() {
		mu.Lock()
		mcpSeen, mcpMade = map[string]bool{}, map[string]bool{}
		acpMode, acpc, acpSess, bridges, acpKeyRuns = false, nil, map[string]*asess{}, map[string]*asess{}, map[string][]*run{}
		acpBuiltins, acpCwd, brainDir, agyMcpDir, acpSlots, runTTL = "deny", savedCwd, savedBrain, savedMcp, savedSlots, savedTTL
		mu.Unlock()
	})
	e.ts = testServer(t)
	e.ts.Client().Timeout = 10 * time.Second
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("agy log:\n%s", strings.Join(e.lines(), "\n"))
		}
	})
	t.Cleanup(acpShutdown) // runs before the server is closed, so no request is left hanging
	bridgeURL, proxyToken = e.ts.URL+"/mcp", "tok"
	return e
}

func (e *acpEnv) post(key, body string) string {
	e.t.Helper()
	code, out, _ := do(e.t, e.ts, "POST", "/v1/chat/completions", body, "X-Opencode-Session-Id", key)
	if code != 200 {
		e.t.Fatalf("status %d: %s", code, out)
	}
	return out
}

func body(msgs string, tools string) string {
	if tools == "" {
		return `{"stream":true,"messages":` + msgs + `}`
	}
	return `{"stream":true,"messages":` + msgs + `,"tools":` + tools + `}`
}

type sseReply struct {
	text, think, finish, raw string
	calls                    []queuedCall
	usage                    any
}

func parseReply(t *testing.T, raw string) sseReply {
	t.Helper()
	r := sseReply{raw: raw}
	for _, line := range strings.Split(raw, "\n") {
		if !strings.HasPrefix(line, "data: {") {
			continue
		}
		j := mustParse(t, line[6:])
		if u := get(j, "usage"); truthy(u) {
			r.usage = u
		}
		if ch, _ := get(j, "choices").([]any); len(ch) > 0 {
			d := get(ch[0], "delta")
			if c, ok := get(d, "content").(string); ok {
				r.text += c
			}
			if c, ok := get(d, "reasoning_content").(string); ok {
				r.think += c
			}
			if f, ok := get(ch[0], "finish_reason").(string); ok {
				r.finish = f
			}
			calls, _ := get(d, "tool_calls").([]any)
			for _, c := range calls {
				r.calls = append(r.calls, queuedCall{toStr(get(c, "id")), get(get(c, "function"), "name"), toStr(get(get(c, "function"), "arguments"))})
			}
		}
	}
	return r
}

func (e *acpEnv) lines() []string {
	b, _ := os.ReadFile(e.log)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (e *acpEnv) count(sub string) int {
	n := 0
	for _, l := range e.lines() {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return n
}

func (e *acpEnv) waitLog(sub string) {
	e.t.Helper()
	for i := 0; i < 500; i++ {
		if e.count(sub) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for %q in the agy log:\n%s", sub, strings.Join(e.lines(), "\n"))
}

// in returns what the proxy sent agy: the params of every message with that method.
func (e *acpEnv) in(method string) []any {
	var out []any
	for _, l := range e.lines() {
		if strings.HasPrefix(l, "IN ") {
			if m := mustParse(e.t, l[3:]); get(m, "method") == method {
				out = append(out, get(m, "params"))
			}
		}
	}
	return out
}

func promptTexts(e *acpEnv) []string {
	var out []string
	for _, p := range e.in("session/prompt") {
		var b strings.Builder
		for _, blk := range get(p, "prompt").([]any) {
			b.WriteString(toStr(get(blk, "text")))
		}
		out = append(out, b.String())
	}
	return out
}

func assistantCalls(calls []queuedCall) string {
	var tc []any
	for _, c := range calls {
		tc = append(tc, obj{{"id", c.id}, {"type", "function"}, {"function", obj{{"name", c.name}, {"arguments", c.args}}}})
	}
	return stringify(obj{{"role", "assistant"}, {"content", ""}, {"tool_calls", tc}})
}

func toolJSON(id, content string) string {
	return stringify(obj{{"role", "tool"}, {"tool_call_id", id}, {"content", content}})
}

func TestACPStreamedReply(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	r := parseReply(t, e.post("k", body("["+um("MODE:think MODE:echo <<hello world>>")+"]", "")))
	if r.text != "hello world" || r.think != "hmm " || r.finish != "stop" || !strings.HasSuffix(r.raw, "data: [DONE]\n\n") {
		t.Errorf("reply %+v", r)
	}
	ns := e.in("session/new")
	if len(ns) != 1 || get(ns[0], "cwd") != acpCwd || len(get(ns[0], "mcpServers").([]any)) != 0 {
		t.Fatalf("session/new %v", ns)
	}
	if app := toStr(get(get(get(get(ns[0], "_meta"), "antigravity"), "systemPrompt"), "append")); !strings.Contains(app, "Default style") {
		t.Errorf("append %q", app)
	}
	if sm := e.in("session/set_model"); len(sm) != 1 || get(sm[0], "modelId") != defaultModel {
		t.Errorf("set_model %v", sm)
	}
	if p := promptTexts(e); len(p) != 1 || p[0] != "User: MODE:think MODE:echo <<hello world>>" {
		t.Errorf("prompts %q", p)
	}
	if !strings.Contains(logs(), "usage gemini-4-neon-medium in=100 out=10 cached=50 total=160 ctx=1000/1048576\n") {
		t.Errorf("log %q", logs())
	}
	if e.count("EV start") != 1 {
		t.Error("one agy acp process expected")
	}
}

func TestACPToolRoundTripThroughTheRelay(t *testing.T) {
	e := startACP(t)
	msgs := um("MODE:tool <<alpha|{\"x\":1}>>")
	r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 1 || r1.calls[0].name != "alpha" || r1.calls[0].args != `{"x":1}` {
		t.Fatalf("first response: %+v", r1)
	}
	if r1.text != "" || r1.think != "" {
		t.Errorf("a bridged call must not also show as text: %+v", r1)
	}
	r2 := parseReply(t, e.post("k", body("["+msgs+","+assistantCalls(r1.calls)+","+toolJSON(r1.calls[0].id, "A-result")+"]", toolsA)))
	if r2.text != "[A-result]" || r2.finish != "stop" {
		t.Errorf("second response: %+v", r2)
	}
	ns := e.in("session/new")
	srv := get(ns[0], "mcpServers").([]any)
	if len(ns) != 1 || len(srv) != 1 || get(srv[0], "name") != "ocb0" || get(srv[0], "command") != exePath() || stringify(get(srv[0], "args")) != `["mcp-stdio"]` {
		t.Fatalf("session/new %v", ns)
	}
	env := map[string]string{}
	for _, kv := range get(srv[0], "env").([]any) {
		env[toStr(get(kv, "name"))] = toStr(get(kv, "value"))
	}
	if env["AGY_BRIDGE_TOKEN"] != "tok" || len(env["AGY_BRIDGE_ID"]) < 32 || env["AGY_BRIDGE_URL"] != e.ts.URL+"/mcp" {
		t.Errorf("relay environment %v", env)
	}
	if n := len(e.in("session/prompt")); n != 1 {
		t.Errorf("the turn spans both responses but %d prompts were sent", n)
	}
	e.waitLog("EV tools ocb0 alpha")
	if e.count("EV permission mcp_ocb0_alpha true") != 1 {
		t.Errorf("the session's own tool must be allowed:\n%s", strings.Join(e.lines(), "\n"))
	}
	if b, _ := os.ReadFile(e.ssLog); len(b) != 0 {
		t.Error("ss was run: the ACP backend must not guess the agy process")
	}
}

func TestACPLeanAgentHasNoPlaceholderServers(t *testing.T) {
	dir, err := leanWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	agent, err := os.ReadFile(filepath.Join(dir, ".agents", "agents", leanAgentName+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agent), "tools: []\n") || strings.Contains(string(agent), "mcpServers:") {
		t.Errorf("lean agent must disable builtins without placeholder servers: %s", agent)
	}
	if !strings.Contains(string(agent), "\nexcludeDefaultComponents: true\n") {
		t.Errorf("lean agent must leave out agy's own instructions and the user's skills: %s", agent)
	}
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")
	e.post("k", body("["+um("hello")+"]", toolsA))
	ns := e.in("session/new")
	if len(ns) != 1 {
		t.Fatalf("session/new: %v", ns)
	}
	servers, ok := get(ns[0], "mcpServers").([]any)
	if !ok || len(servers) != 1 || get(servers[0], "name") != "ocb0" || get(servers[0], "command") != exePath() || stringify(get(servers[0], "args")) != `["mcp-stdio"]` || len(get(servers[0], "env").([]any)) != 3 {
		t.Fatalf("ACP server spec: %v", get(ns[0], "mcpServers"))
	}
}

func TestACPConcurrentSessionsDoNotCrossTheirToolCalls(t *testing.T) {
	t.Run("direct", func(t *testing.T) {
		checkACPConcurrentTools(t, false)
	})
	t.Run("lean by default", func(t *testing.T) {
		checkACPConcurrentTools(t, true, "AGY_PROXY_ACP_LEAN", "", "FAKE_LAZY_TOOLS", "1")
	})
}

func checkACPConcurrentTools(t *testing.T, wantLean bool, env ...string) {
	e := startACP(t, env...)
	var wg sync.WaitGroup
	got := make([]string, 2)
	for i, who := range []string{"A", "B"} {
		wg.Add(1)
		go func(i int, who string) {
			defer wg.Done()
			msgs := um("MODE:tool <<alpha|{\"who\":\"" + who + "\"}>>")
			r1 := parseReply(t, e.post("k"+who, body("["+msgs+"]", toolsA)))
			if len(r1.calls) != 1 || r1.calls[0].args != `{"who":"`+who+`"}` {
				t.Errorf("%s got calls %+v", who, r1.calls)
				return
			}
			time.Sleep(200 * time.Millisecond) // both calls are parked at once
			r2 := parseReply(t, e.post("k"+who, body("["+msgs+","+assistantCalls(r1.calls)+","+toolJSON(r1.calls[0].id, "res-"+who)+"]", toolsA)))
			got[i] = r2.text
		}(i, who)
	}
	wg.Wait()
	if got[0] != "[res-A]" || got[1] != "[res-B]" {
		t.Errorf("results %q", got)
	}
	names := map[string]bool{}
	ids := map[string]bool{}
	for _, p := range e.in("session/new") {
		s := get(p, "mcpServers").([]any)[0]
		name := toStr(get(s, "name"))
		names[name] = true
		if wantLean {
			prompt := toStr(get(get(get(get(p, "_meta"), "antigravity"), "systemPrompt"), "append"))
			if !strings.Contains(prompt, "Use only the MCP server named "+strconv.Quote(name)) {
				t.Errorf("session %s did not receive its MCP server name", name)
			}
		}
		for _, kv := range get(s, "env").([]any) {
			if get(kv, "name") == "AGY_BRIDGE_ID" {
				ids[toStr(get(kv, "value"))] = true
			}
		}
	}
	if len(names) != 2 || len(ids) != 2 {
		t.Errorf("sessions must have their own server name and bridge id: %v %v", names, ids)
	}
}

func TestACPLeanAgentRestoresToolSchemaAfterChildExit(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_RESUME_FAIL", "resume")
	u1, a1, u2 := um("MODE:echo <<one>>"), am("one"), um("MODE:echo <<two>>")
	e.post("k", body("["+u1+"]", toolsA))
	e.post("k", body("["+u1+","+a1+","+um("MODE:die")+"]", toolsA))
	r := parseReply(t, e.post("k", body("["+u1+","+a1+","+u2+"]", toolsA)))
	if r.text != "two" || e.count("EV lean agent") != 2 {
		t.Errorf("lean agent should start twice and recover: %q", r.text)
	}
	for _, method := range []string{"session/new", "session/load"} {
		params := e.in(method)
		if len(params) != 1 {
			t.Fatalf("%s: got %d calls", method, len(params))
		}
		prompt := toStr(get(get(get(get(params[0], "_meta"), "antigravity"), "systemPrompt"), "append"))
		if !strings.Contains(prompt, `alpha: {"type":"object","properties":{"x":{"type":"number"}}}`) {
			t.Errorf("%s: tool schema missing from %q", method, prompt)
		}
	}
	changed := strings.Replace(toolsA, `"number"`, `"string"`, 1)
	u3 := um("other schema")
	e.post("k", body("["+u1+","+a1+","+u2+","+am("two")+","+u3+"]", changed))
	if len(e.in("session/new")) != 1 || len(e.in("session/load")) != 2 {
		t.Error("a changed schema must reload the existing lean session")
	}
	app := toStr(get(get(get(get(e.in("session/load")[1], "_meta"), "antigravity"), "systemPrompt"), "append"))
	if !strings.Contains(app, `"x":{"type":"string"}`) {
		t.Errorf("updated schema missing: %s", app)
	}
	newCatalog := strings.Replace(changed, `"description":"d"`, `"description":"new catalog"`, 1)
	e.post("k", body("["+u1+","+a1+","+u2+","+am("two")+","+u3+","+am("ok")+","+um("other catalog")+"]", newCatalog))
	if len(e.in("session/new")) != 1 || len(e.in("session/load")) != 3 {
		t.Error("a changed tool description must reload the existing lean session")
	}
}

func TestACPLeanSelection(t *testing.T) {
	saved := acpBuiltins
	t.Cleanup(func() { acpBuiltins = saved })
	for _, tc := range []struct {
		lean, builtins string
		want           bool
	}{
		{"", "deny", true},
		{"", "allow", false},
		{"0", "deny", false},
		{"1", "deny", true},
		{"1", "allow", true}, // startup rejects this explicit combination
	} {
		t.Setenv("AGY_PROXY_ACP_LEAN", tc.lean)
		acpBuiltins = tc.builtins
		if got := acpLean(); got != tc.want {
			t.Errorf("lean=%q builtins=%q: got %v, want %v", tc.lean, tc.builtins, got, tc.want)
		}
	}
}

func TestACPLeanMCPPermissionMatchesSessionAndTool(t *testing.T) {
	t.Setenv("AGY_PROXY_ACP_LEAN", "1")
	sess := &asess{slot: "ocb2", tools: []any{obj{{"name", "alpha"}}}}
	for _, tc := range []struct {
		server, tool string
		allowed      bool
	}{
		{"ocb2", "alpha", true},
		{"ocb2", waitTool, true},
		{"ocb2", "other", false},
		{"ocb3", "alpha", false},
		{"", "alpha", false},
	} {
		call := obj{{"name", "call_mcp_tool"}, {"rawInput", obj{{"ServerName", tc.server}, {"ToolName", tc.tool}}}}
		if got := acpAllowed(sess, call); got != tc.allowed {
			t.Errorf("%q/%q: got %v, want %v", tc.server, tc.tool, got, tc.allowed)
		}
	}
}

func TestACPPermissionPolicy(t *testing.T) {
	run := func(t *testing.T, builtins, msg string) (sseReply, *acpEnv) {
		e := startACP(t)
		acpBuiltins = builtins
		return parseReply(t, e.post("k", body("["+um(msg)+"]", toolsA))), e
	}
	t.Run("a built-in is rejected by default", func(t *testing.T) {
		if r, e := run(t, "deny", "MODE:builtin"); r.text != "builtin:declined" || e.count("EV permission run_command false") != 1 || r.think != "" {
			t.Errorf("%+v", r)
		}
	})
	t.Run("a built-in is allowed with AGY_PROXY_ACP_BUILTINS=allow, shown as reasoning", func(t *testing.T) {
		r, e := run(t, "allow", "MODE:builtin")
		if r.text != "builtin:allowed" || !strings.Contains(r.think, "▸ run_command {\"CommandLine\":\"echo hi\"}") || !strings.Contains(r.think, "out-of-run_command") || e.count("EV permission run_command true") != 1 {
			t.Errorf("%+v", r)
		}
		app := toStr(get(get(get(get(e.in("session/new")[0], "_meta"), "antigravity"), "systemPrompt"), "append"))
		for _, misleading := range []string{"read, edit", "Use them for all real work", "asks before they run", "150 seconds"} {
			if strings.Contains(app, misleading) {
				t.Errorf("guidance promises %q: %s", misleading, app)
			}
		}
	})
	for _, b := range []string{"deny", "allow"} {
		t.Run("the global opencode server is always rejected, builtins="+b, func(t *testing.T) {
			if r, e := run(t, b, "MODE:global"); r.text != "global:declined" || e.count("EV permission mcp_opencode_read false") != 1 {
				t.Errorf("%+v", r)
			}
		})
	}
	t.Run("a model that stops after a declined call is told why, once, in the same response", func(t *testing.T) {
		r, e := run(t, "deny", "MODE:silent")
		if r.text != "switched" || len(e.in("session/prompt")) != 2 || !strings.Contains(promptTexts(e)[1], "declined automatically") {
			t.Errorf("%+v %q", r, promptTexts(e))
		}
		if !strings.Contains(toStr(get(get(get(get(e.in("session/new")[0], "_meta"), "antigravity"), "systemPrompt"), "append")), "declined automatically") {
			t.Error("the system prompt must explain declined built-ins")
		}
	})
	t.Run("an MCP rejection does not imply that built-ins are disabled", func(t *testing.T) {
		r, e := run(t, "allow", "MODE:silent <<global>>")
		p := promptTexts(e)
		if r.text != "switched" || len(p) != 2 || !strings.Contains(p[1], "mcp_opencode_read") ||
			strings.Contains(p[1], "built-in") {
			t.Errorf("%+v %q", r, p)
		}
	})
}

func TestOwnReadsAreTheOnlyBuiltInsLetThrough(t *testing.T) {
	saved1, saved2 := agyMcpDir, brainDir
	defer func() { agyMcpDir, brainDir = saved1, saved2 }()
	agyMcpDir, brainDir = "/m", "/b"
	s := &asess{id: "sid1", slot: "ocb2"}
	call := func(name, kind, path string) any {
		return obj{{"name", name}, {"kind", kind}, {"rawInput", obj{{"Path", path}}}}
	}
	for _, c := range []struct {
		tc   any
		want bool
	}{
		{call("mcp_ocb2_read", "other", ""), true},
		{call("mcp_ocb20_read", "other", ""), false},
		{call("mcp_ocb3_read", "other", ""), false},
		{call("mcp_opencode_read", "other", ""), false},
		{call("run_command", "execute", ""), false},
		{call("read_file", "read", "/m/ocb2/read.json"), true},
		{call("read_file", "read", "file:///m/ocb2/read.json"), true},
		{call("read_file", "read", "/m/ocb2/../ocb3/read.json"), false},
		{call("read_file", "read", "/m/ocb3/read.json"), false},
		{call("read_file", "read", "/m/ocb2"), false},
		{call("write_to_file", "edit", "/m/ocb2/x.json"), false},
		{call("read_file", "read", "/b/sid1/.system_generated/steps/4/output.txt"), true},
		{call("read_file", "read", "/b/sid2/.system_generated/steps/4/output.txt"), false},
		{call("read_file", "read", "/b/sid1/other.txt"), false},
		{call("read_file", "read", "/etc/passwd"), false},
	} {
		if got := acpAllowed(s, c.tc); got != c.want {
			t.Errorf("%s: allowed=%v, want %v", stringify(c.tc), got, c.want)
		}
	}
}

// A turn's hang-up on the response it is feeding stops it: session/cancel goes to agy, and the
// session takes the next prompt.
func TestACPHangUpCancelsAndTheSessionStaysUsable(t *testing.T) {
	e := startACP(t)
	u1, a1 := um("MODE:echo <<one>>"), am("one")
	e.post("k", body("["+u1+"]", ""))

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", e.ts.URL+"/v1/chat/completions", strings.NewReader(body("["+u1+","+a1+","+um("MODE:slow")+"]", "")))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("X-Opencode-Session-Id", "k")
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	for got := ""; !strings.Contains(got, "t0 "); {
		n, err := resp.Body.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		got += string(buf[:n])
	}
	cancel()
	e.waitLog("EV cancel fake-1")

	r := parseReply(t, e.post("k", body("["+u1+","+a1+","+um("MODE:echo <<three>>")+"]", "")))
	if r.text != "three" || e.count("EV start") != 1 || len(e.in("session/new")) != 1 {
		t.Errorf("the next turn must run on the same session: %+v\n%s", r, strings.Join(e.lines(), "\n"))
	}
	if p := promptTexts(e); len(p) != 3 || strings.Contains(p[2], "one") && !strings.Contains(p[2], "MODE:echo <<three>>") {
		t.Errorf("prompts %q", p)
	}
}

// Part 1's fix, for ACP: a hang-up on the response after a tool result stops the turn.
func TestACPHangUpAfterAToolResultStopsTheTurn(t *testing.T) {
	e := startACP(t)
	msgs := um("MODE:tool SLOWAFTER <<alpha|{}>>")
	r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
	ctx, cancel := context.WithCancel(context.Background())
	b := body("["+msgs+","+assistantCalls(r1.calls)+","+toolJSON(r1.calls[0].id, "R")+"]", toolsA)
	req, _ := http.NewRequestWithContext(ctx, "POST", e.ts.URL+"/v1/chat/completions", strings.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("X-Opencode-Session-Id", "k")
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	for got := ""; !strings.Contains(got, "[R]"); {
		n, err := resp.Body.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		got += string(buf[:n])
	}
	cancel()
	e.waitLog("EV cancel fake-1")
}

// An idle turn is cancelled like a hang-up, and its parked call is released.
func TestACPIdleTurnIsCancelledAndItsParkedCallsReleased(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	runTTL = 500
	r1 := parseReply(t, e.post("k", body("["+um("MODE:tool <<alpha|{}>>")+"]", toolsA)))
	if len(r1.calls) != 1 {
		t.Fatalf("%+v", r1)
	}
	e.waitLog("EV cancel fake-1")
	e.waitLog("EV result alpha cancelled: the turn was stopped")
	waitFor(t, "the run to be forgotten", func() bool { return len(runsByCall) == 0 })
	if !strings.Contains(logs(), "stopped: no activity for 0 min, run stopped") {
		t.Errorf("log %q", logs())
	}
}

func TestACPSecondTurnSendsOnlyTheNewMessages(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	u1, a1, u2 := um("MODE:echo <<one>>"), am("one"), um("MODE:echo <<two>>")
	e.post("k", body("["+`{"role":"system","content":"S1"}`+","+u1+"]", ""))
	r := parseReply(t, e.post("k", body("["+`{"role":"system","content":"S1"}`+","+u1+","+a1+","+u2+"]", "")))
	p := promptTexts(e)
	if r.text != "two" || len(e.in("session/new")) != 1 || len(p) != 2 || !strings.HasSuffix(p[1], "\n\nUser: MODE:echo <<two>>") || strings.Contains(p[1], "one") || !strings.HasPrefix(p[1], "The latest user message replaces") {
		t.Errorf("second turn: %+v %q", r, p)
	}
	if !strings.Contains(logs(), "resume k conv=fake-1 send=1/3\n") {
		t.Errorf("log %q", logs())
	}
	// the system prompt changed: said in the prompt, the session is kept
	e.post("k", body("["+`{"role":"system","content":"S2"}`+","+u1+","+a1+","+u2+","+am("two")+","+um("MODE:echo <<three>>")+"]", ""))
	if p := promptTexts(e); len(p) != 3 || !strings.HasPrefix(p[2], "System (updated instructions, replace the earlier ones): S2\n\n") || len(e.in("session/new")) != 1 {
		t.Errorf("third turn: %q", p)
	}
}

func TestACPChangedHistoryModelOrToolsStartANewSession(t *testing.T) {
	e := startACP(t)
	u1, a1, u2 := um("MODE:echo <<one>>"), am("one"), um("MODE:echo <<two>>")
	e.post("k", body("["+u1+"]", ""))
	e.post("k", body("["+um("MODE:echo <<edited>>")+","+a1+","+u2+"]", "")) // edited history
	if n := len(e.in("session/new")); n != 2 {
		t.Fatalf("an edited history needs a new session, have %d", n)
	}
	if p := promptTexts(e); !strings.HasPrefix(p[1], "User: MODE:echo <<edited>>\n\nAssistant: one\n\nUser: MODE:echo <<two>>") {
		t.Errorf("a new session is primed with the full history: %q", p[1])
	}
	e.post("k", body("["+um("MODE:echo <<edited>>")+","+a1+","+u2+","+am("two")+","+um("x")+"]", "")) // extends the second: same session
	if n := len(e.in("session/new")); n != 2 {
		t.Errorf("an extended history keeps its session, have %d", n)
	}
	e.post("k", body("["+um("MODE:echo <<edited>>")+","+a1+","+u2+","+am("two")+","+um("x")+","+am("ok")+","+um("y")+"]", toolsA)) // other tools
	if n := len(e.in("session/new")); n != 3 {
		t.Errorf("another tool list needs a new session, have %d", n)
	}
	e.post("k", `{"stream":true,"model":"gemini-3.8-flash-low","messages":[`+um("MODE:echo <<edited>>")+","+a1+","+u2+","+am("two")+","+um("x")+","+am("ok")+","+um("y")+`],"tools":`+toolsA+`}`)
	if n := len(e.in("session/new")); n != 4 {
		t.Errorf("another model needs a new session, have %d", n)
	}
	if sm := e.in("session/set_model"); get(sm[3], "modelId") != "gemini-3.8-flash-low" {
		t.Errorf("set_model %v", sm)
	}
}

func TestACPChildDeathRecovers(t *testing.T) {
	for _, c := range []struct{ fail, wantMethods string }{
		{"", "session/resume"},
		{"resume", "session/resume,session/load"},
		{"all", "session/resume,session/load,session/new"},
	} {
		t.Run("resume failing: "+c.fail, func(t *testing.T) {
			e := startACP(t, "FAKE_RESUME_FAIL", c.fail)
			u1, a1, u2, u3 := um("first"), am("ok"), um("MODE:die"), um("MODE:echo <<three>>")
			e.post("k", body("["+u1+"]", toolsA))
			r := parseReply(t, e.post("k", body("["+u1+","+a1+","+u2+"]", toolsA)))
			if !strings.Contains(r.text, "dying") || !strings.Contains(r.text, "[agy error: agy acp exited") || r.finish != "stop" {
				t.Fatalf("the turn that was running when agy died is told: %+v", r)
			}
			r = parseReply(t, e.post("k", body("["+u1+","+a1+","+u3+"]", toolsA)))
			if r.text != "three" || e.count("EV start") != 2 {
				t.Fatalf("recovery: %+v\n%s", r, strings.Join(e.lines(), "\n"))
			}
			var got []string
			for _, l := range e.lines() {
				for _, m := range []string{"session/resume", "session/load", "session/new"} {
					if strings.HasPrefix(l, "IN ") && strings.Contains(l, `"method":"`+m+`"`) && !(m == "session/new" && len(got) == 0) {
						got = append(got, m)
					}
				}
			}
			if strings.Join(got, ",") != c.wantMethods {
				t.Errorf("reopened with %v, want %s", got, c.wantMethods)
			}
			if c.fail == "all" {
				if p := promptTexts(e); !strings.Contains(p[len(p)-1], "User: first\n\nAssistant: ok\n\nUser: MODE:echo <<three>>") {
					t.Errorf("a new session after a failed reopen gets the full history: %q", p[len(p)-1])
				}
			} else if resumed := e.in("session/resume"); get(resumed[0], "sessionId") != "fake-1" || get(get(resumed[0], "mcpServers").([]any)[0], "name") != "ocb0" {
				t.Errorf("resume params %v", resumed[0])
			}
		})
	}
}

func TestACPUsageIsContextOccupancy(t *testing.T) {
	e := startACP(t)
	u1, a1 := um("MODE:echo USED:4000 <<"+strings.Repeat("a", 80)+">>"), am(strings.Repeat("a", 80))
	r := parseReply(t, e.post("k", body("["+u1+"]", "")))
	num := func(k string) string { return toStr(get(r.usage, k)) }
	if num("prompt_tokens") != "3980" || num("completion_tokens") != "20" || num("total_tokens") != "4000" || toStr(get(get(r.usage, "prompt_tokens_details"), "cached_tokens")) != "0" {
		t.Errorf("first response: %s", stringify(r.usage))
	}
	r = parseReply(t, e.post("k", body("["+u1+","+a1+","+um("MODE:echo USED:6000 <<aaaaaaaa>>")+"]", "")))
	if num("prompt_tokens") != "5998" || num("completion_tokens") != "2" || num("total_tokens") != "6000" || toStr(get(get(r.usage, "prompt_tokens_details"), "cached_tokens")) != "4000" {
		t.Errorf("second response (4000 already in context): %s", stringify(r.usage))
	}
	// a response that ends in tool_calls reports it too, before session/prompt has returned
	r = parseReply(t, e.post("t", body("["+um("MODE:tool USED:5000 <<alpha|{}>>")+"]", toolsA)))
	if r.finish != "tool_calls" || toStr(get(r.usage, "total_tokens")) != "5000" || toStr(get(r.usage, "prompt_tokens")) != "5000" {
		t.Errorf("tool_calls response: %s", stringify(r.usage))
	}
	// non-streaming
	_, out, _ := do(t, e.ts, "POST", "/v1/chat/completions", `{"messages":[`+um("MODE:echo USED:700 <<abcd>>")+`]}`)
	if !strings.Contains(out, `"usage":{"prompt_tokens":699,"completion_tokens":1,"total_tokens":700,`) || !strings.Contains(out, `"content":"abcd"`) {
		t.Errorf("non-streaming: %s", out)
	}
}

func TestACPNonStreamingRequestsGetNoTools(t *testing.T) {
	e := startACP(t)
	_, out, _ := do(t, e.ts, "POST", "/v1/chat/completions", `{"stream":false,"messages":[`+um("MODE:echo <<plain>>")+`],"tools":`+toolsA+`}`)
	if !strings.Contains(out, `"content":"plain"`) || len(get(e.in("session/new")[0], "mcpServers").([]any)) != 0 {
		t.Errorf("%s", out)
	}
}

// Build a large synthetic prompt for session and trimming tests.
func agentSystemPrompt() string {
	var b strings.Builder
	b.WriteString("# Role\nYou are a coding agent. Always use the tools.\n\n<available_skills>\n")
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&b, "  <skill><id>skill-%d</id><description>Use when the task involves topic %d; follow its steps.</description></skill>\n", i, i)
	}
	b.WriteString("</available_skills>\n\n## Tools\n")
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&b, "- tool_%d(arg: string): does thing %d. You MUST call it only when asked.\n", i, i)
	}
	b.WriteString("\n<mcp_instructions>\nNever guess. Prefer short answers.\n</mcp_instructions>\n")
	return b.String()
}

// Only the bridge policy belongs in systemPrompt.append.
func TestACPSystemPromptIsInThePromptNotInAppend(t *testing.T) {
	sys := agentSystemPrompt()
	if len(sys) < 55000 {
		t.Fatalf("test prompt is only %d bytes", len(sys))
	}
	appendOf := func(e *acpEnv, i int) any {
		return get(get(get(get(e.in("session/new")[i], "_meta"), "antigravity"), "systemPrompt"), "append")
	}
	t.Run("a long system prompt", func(t *testing.T) {
		e := startACP(t)
		sysMsg := `{"role":"system","content":` + stringify(sys) + `}`
		r := parseReply(t, e.post("k", body("["+sysMsg+","+um("MODE:echo <<ok>>")+"]", toolsA)))
		app := toStr(appendOf(e, 0))
		p := promptTexts(e)[0]
		if r.text != "ok" || strings.Contains(app, "available_skills") || !strings.Contains(app, "this session's MCP server") || len(app) > 3000 {
			t.Errorf("append must hold only the proxy's policy: %d bytes", len(app))
		}
		if !strings.HasPrefix(p, "System: # Role\n") || !strings.Contains(p, "</mcp_instructions>\n\n\nUser: MODE:echo <<ok>>") {
			t.Errorf("the system prompt belongs in the first prompt: %.80q ... %.80q", p, p[max(0, len(p)-80):])
		}
		// the second turn sends only the new message, not the system prompt again
		a1 := am("ok")
		parseReply(t, e.post("k", body("["+sysMsg+","+um("MODE:echo <<ok>>")+","+a1+","+um("MODE:echo <<two>>")+"]", toolsA)))
		if p := promptTexts(e); len(p) != 2 || len(p[1]) > 400 || strings.Contains(p[1], "available_skills") || len(e.in("session/new")) != 1 {
			t.Errorf("second prompt: %d bytes", len(p[1]))
		}
	})
	t.Run("agy refuses the append: the policy moves into the prompt text too", func(t *testing.T) {
		e := startACP(t, "FAKE_APPEND_MAX", "100", "AGY_PROXY_ACP_LEAN", "1")
		r := parseReply(t, e.post("k", body(`[{"role":"system","content":"SYS"},`+um("MODE:echo <<ok>>")+`]`, toolsA)))
		ns := e.in("session/new")
		if len(ns) != 2 {
			t.Fatalf("got %d session/new calls, want 2", len(ns))
		}
		servers := get(ns[1], "mcpServers").([]any)
		if len(servers) != 1 || toStr(get(servers[0], "name")) == "" || get(servers[0], "command") != exePath() {
			t.Fatalf("fallback must register an MCP server: %s", stringify(servers))
		}
		name := toStr(get(servers[0], "name"))
		if p := promptTexts(e)[0]; r.text != "ok" || len(ns) != 2 || get(ns[1], "_meta") != undefined || !strings.HasPrefix(p, "System: Default style") || !strings.Contains(p, "\n\nSystem: SYS\n\nUser: ") {
			t.Errorf("%+v %d session/new, prompt %.100q", r, len(ns), p)
		}
		if p := promptTexts(e)[0]; !strings.Contains(p, "Use only the MCP server named "+strconv.Quote(name)+" for this session.") {
			t.Errorf("fallback prompt missing registered MCP server %q: %s", name, p)
		}
	})
	t.Run("nothing of the proxy's own to say: no append at all", func(t *testing.T) {
		e := startACP(t)
		saved := caveman
		caveman = ""
		defer func() { caveman = saved }()
		parseReply(t, e.post("k", body(`[{"role":"system","content":"SYS"},`+um("MODE:echo <<ok>>")+`]`, "")))
		if get(e.in("session/new")[0], "_meta") != undefined || !strings.HasPrefix(promptTexts(e)[0], "System: SYS\n\n") {
			t.Errorf("%s", stringify(e.in("session/new")[0]))
		}
	})
}

// agy reports API failures as message text and retries for minutes: none of it reaches the
// client as content; the turn is cancelled after acpErrAttempts and ends like any backend error.
func TestACPAPIErrorTextFailsFastAndStaysOutOfTheContent(t *testing.T) {
	t.Run("retrying 429: cancelled after the third attempt", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)
		start := time.Now()
		r := parseReply(t, e.post("k", body("["+um("MODE:apierr")+"]", toolsA)))
		want := "[agy error: API error 429 RESOURCE_EXHAUSTED: Resource has been exhausted (e.g. check quota). (attempt 3); cancelled after 3 attempts]"
		if r.text != want || r.finish != "stop" || strings.Contains(r.raw, "⚠") || time.Since(start) > 3*time.Second {
			t.Errorf("%q finish=%s in %s", r.text, r.finish, time.Since(start))
		}
		e.waitLog("EV cancel fake-1")
		if n := e.count("EV apierr"); n < 3 || n > 4 {
			t.Errorf("the fake sent %d attempts", n)
		}
		if n := strings.Count(logs(), "giving up after 3 attempts"); n != 1 || !strings.Contains(logs(), "API error 429 RESOURCE_EXHAUSTED") {
			t.Errorf("one log line with the code expected: %q", logs())
		}
		mu.Lock()
		kept := len(sessions["k"])
		mu.Unlock()
		if kept != 0 {
			t.Error("a failed turn must not be remembered")
		}
		// the proxy goes on: the next turn works
		if r := parseReply(t, e.post("k2", body("["+um("MODE:echo <<fine>>")+"]", ""))); r.text != "fine" {
			t.Errorf("%+v", r)
		}
	})
	t.Run("non-streaming", func(t *testing.T) {
		e := startACP(t)
		code, out, _ := do(t, e.ts, "POST", "/v1/chat/completions", `{"messages":[`+um("MODE:apierr")+`]}`)
		if code != 502 || !strings.Contains(out, "API error 429 RESOURCE_EXHAUSTED") || strings.Contains(out, "⚠") {
			t.Errorf("%d %s", code, out)
		}
	})
	t.Run("one failed attempt, then an answer", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t)
		r := parseReply(t, e.post("k", body("["+um("MODE:apiretry")+"]", "")))
		if r.text != "answer" || !strings.Contains(logs(), "1 API error attempt(s), then an answer") {
			t.Errorf("%q %q", r.text, logs())
		}
	})
	t.Run("an error that agy does not retry ends the turn with it", func(t *testing.T) {
		e := startACP(t)
		r := parseReply(t, e.post("k", body("["+um("MODE:apionce")+"]", "")))
		if r.text != "[agy error: API error 400 INVALID_ARGUMENT: bad schema]" || strings.Contains(r.raw, "⚠") {
			t.Errorf("%q", r.text)
		}
	})
	t.Run("an exhausted quota is an error, not an answer", func(t *testing.T) {
		e := startACP(t)
		r := parseReply(t, e.post("k", body("["+um("MODE:quota")+"]", "")))
		if r.text != "[agy error: API error 429 RESOURCE_EXHAUSTED: Individual quota reached. Resets in 3h42m48s.]" {
			t.Errorf("%q", r.text)
		}
	})
	t.Run("text that only starts like an error is passed on whole", func(t *testing.T) {
		e := startACP(t)
		r := parseReply(t, e.post("k", body("["+um("MODE:warn")+"]", "")))
		if r.text != "⚠ careful: x\nmore" {
			t.Errorf("%q", r.text)
		}
	})
}

func TestACPUsageLogHasNumbersOnly(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	r := parseReply(t, e.post("k", body("["+um("NOUSAGE MODE:echo <<x>>")+"]", "")))
	if r.text != "x" || strings.Contains(logs(), "undefined") || !strings.Contains(logs(), "usage gemini-4-neon-medium in=0 out=0 cached=0 total=0 ctx=0/0\n") {
		t.Errorf("%q %q", r.text, logs())
	}
}

func TestACPImagesAreSentAsImageBlocks(t *testing.T) {
	e := startACP(t)
	content := `[{"type":"text","text":"MODE:echo <<x>>"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0="}}]`
	e.post("k", body(`[{"role":"user","content":`+content+`}]`, ""))
	blocks := get(e.in("session/prompt")[0], "prompt").([]any)
	if len(blocks) != 3 || get(blocks[1], "type") != "image" || get(blocks[1], "mimeType") != "image/png" || get(blocks[1], "data") != "iVBORw0=" ||
		!strings.HasPrefix(toStr(get(blocks[0], "text")), "User: MODE:echo <<x>>") {
		t.Errorf("blocks %s", stringify(blocks))
	}
	if ents, _ := os.ReadDir(imgDir); len(ents) > 0 {
		for _, en := range ents {
			if strings.Contains(en.Name(), "iVBOR") {
				t.Error("no temp file is needed for an image")
			}
		}
	}
}

func TestACPReadOfSavedOutputIsAnsweredLocally(t *testing.T) {
	e := startACP(t)
	brainDir = t.TempDir()
	// agy names each brain directory after the ACP session it belongs to
	f := filepath.Join(brainDir, "fake-1", ".system_generated", "steps", "1", "output.txt")
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, []byte("alpha\nbeta\n"), 0o644)
	r := parseReply(t, e.post("k", body("["+um("MODE:tool <<read|{\"path\":"+stringify(f)+"}>>")+"]", toolsRead)))
	if len(r.calls) != 0 || r.text != "[1: alpha\n2: beta\n[lines 1-2 of 2]]" || r.finish != "stop" {
		t.Errorf("%+v", r)
	}
}

func TestACPBridgeRequestsNeedAKnownSession(t *testing.T) {
	e := startACP(t)
	for _, hdr := range [][]string{nil, {"X-Agy-Bridge", "nope"}} {
		code, out, _ := do(t, e.ts, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, hdr...)
		if code != 404 || out != `{"error":{"message":"unknown bridge session"}}` {
			t.Errorf("%v: %d %s", hdr, code, out)
		}
	}
}

// The child is replaced when its server names are used up, and its relays go with it.
func TestACPServerNamesComeFromAPoolAndTheChildIsRecycled(t *testing.T) {
	e := startACP(t)
	acpSlots = 2
	for _, k := range []string{"a", "b"} {
		e.post(k, body("["+um("MODE:echo <<"+k+">>")+"]", toolsA))
	}
	first := relayPids(e)
	r := parseReply(t, e.post("c", body("["+um("MODE:echo <<c>>")+"]", toolsA)))
	if r.text != "c" || e.count("EV start") != 2 {
		t.Fatalf("%+v\n%s", r, strings.Join(e.lines(), "\n"))
	}
	var names []string
	for _, p := range e.in("session/new") {
		names = append(names, toStr(get(get(p, "mcpServers").([]any)[0], "name")))
	}
	if strings.Join(names, ",") != "ocb0,ocb1,ocb0" {
		t.Errorf("server names %v", names)
	}
	for _, pid := range first {
		waitFor(t, "the first child's relays to be gone", func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
	}
	// a conversation of the first child comes back through session/resume, under a free name
	e.post("a", body("["+um("MODE:echo <<a>>")+","+am("a")+","+um("again")+"]", toolsA))
	rs := e.in("session/resume")
	if len(rs) != 1 || get(get(rs[0], "mcpServers").([]any)[0], "name") != "ocb1" {
		t.Errorf("resume %v", rs)
	}
}

func relayPids(e *acpEnv) (pids []int) {
	for _, l := range e.lines() {
		if strings.HasPrefix(l, "EV relay ") {
			var p int
			fmt.Sscanf(l, "EV relay %d", &p)
			pids = append(pids, p)
		}
	}
	return
}

func TestACPShutdownLeavesNothingRunning(t *testing.T) {
	e := startACP(t)
	msgs := um("MODE:tool <<alpha|{}>>")
	parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
	agy := agyPids(e)
	relays := relayPids(e)
	if len(agy) != 1 || len(relays) != 1 || syscall.Kill(relays[0], 0) != nil {
		t.Fatalf("agy %v relays %v", agy, relays)
	}
	acpShutdown()
	for _, pid := range append(agy, relays...) {
		waitFor(t, "the process to be gone", func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
	}
	// the turn that was waiting for a tool result is finished, not left hanging
	waitFor(t, "the parked call to be released", func() bool { return len(runsByCall) == 0 })
	waitFor(t, "the turn to end", func() bool { s := acpSess["fake-1"]; return s == nil || s.turn == nil })
}

func TestACPChildDyingTakesItsRelaysAlong(t *testing.T) {
	e := startACP(t)
	e.post("k", body("["+um("MODE:echo <<x>>")+"]", toolsA))
	relays := relayPids(e)
	e.post("k", body("["+um("MODE:echo <<x>>")+","+am("x")+","+um("MODE:die")+"]", toolsA))
	for _, pid := range relays {
		waitFor(t, "the relay to be gone", func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
	}
}

func agyPids(e *acpEnv) (pids []int) {
	for _, l := range e.lines() {
		if strings.HasPrefix(l, "EV start ") {
			var p int
			fmt.Sscanf(l, "EV start %d", &p)
			pids = append(pids, p)
		}
	}
	return
}

// A request that lands on a session whose previous turn is still parked on tool results
// stops that turn and runs on the same session.
func TestACPNewRequestStopsTheTurnStillHoldingItsSession(t *testing.T) {
	e := startACP(t)
	u1, a1 := um("MODE:echo <<one>>"), am("one")
	e.post("k", body("["+u1+"]", toolsA))
	r2 := parseReply(t, e.post("k", body("["+u1+","+a1+","+um("MODE:tool <<alpha|{}>>")+"]", toolsA)))
	if r2.finish != "tool_calls" {
		t.Fatalf("%+v", r2)
	}
	// OpenCode never sends the result; the user types something else instead
	r3 := parseReply(t, e.post("k", body("["+u1+","+a1+","+um("MODE:echo <<three>>")+"]", toolsA)))
	if r3.text != "three" || e.count("EV cancel fake-1") != 1 || len(e.in("session/new")) != 1 {
		t.Errorf("%+v\n%s", r3, strings.Join(e.lines(), "\n"))
	}
	e.waitLog("EV result alpha cancelled: the turn was stopped")
}

// The proxy as a process: a bad backend is refused, the token is not passed on to agy, and
// when the proxy is killed outright agy and its relays do not stay behind.
func TestACPProxyProcess(t *testing.T) {
	startProxy := func(env ...string) (*exec.Cmd, func() string) {
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
		ln.Close()
		cmd := exec.Command(os.Args[0])
		f, _ := os.CreateTemp(t.TempDir(), "proxy-out")
		cmd.Stdout, cmd.Stderr = f, f
		out := func() string { b, _ := os.ReadFile(f.Name()); return string(b) }
		cmd.Env = append(os.Environ(), append([]string{"FAKE_PROXY_MAIN=1", "AGY_PROXY_TOKEN=tok", "AGY_PROXY_PORT=" + port}, env...)...)
		return cmd, out
	}
	cmd, out := startProxy("AGY_PROXY_BACKEND=bogus")
	if err := cmd.Run(); err == nil || !strings.Contains(out(), "AGY_PROXY_BACKEND must be print or acp") {
		t.Errorf("%v %q", err, out())
	}

	e := startACP(t, "AGY_PROXY_ACP_LEAN", "") // for its fake agy on PATH and FAKE_* settings only
	t.Setenv("AGY_PROXY_ACP_BUILTINS", "deny")
	cmd, out = startProxy("AGY_PROXY_BACKEND=", "AGY_PROXY_ACP_CWD="+t.TempDir())
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var base string
	for i := 0; i < 100 && base == ""; i++ {
		time.Sleep(20 * time.Millisecond)
		if m := regexp.MustCompile(`listening on (http://\S+)`).FindStringSubmatch(out()); m != nil {
			base = m[1]
		}
	}
	if base == "" {
		t.Fatalf("proxy did not start: %q", out())
	}
	req, _ := http.NewRequest("POST", base+"/v1/chat/completions", strings.NewReader(body("["+um("MODE:envtoken")+"]", toolsA)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if r := parseReply(t, string(b)); r.text != "token in env: false" {
		t.Fatalf("expected reply through the default ACP backend: %q", b)
	}
	if e.count("EV lean agent") != 1 {
		t.Fatal("default ACP backend did not start the lean agent")
	}
	agy, relays := agyPids(e), relayPids(e)
	if len(agy) != 1 || len(relays) != 1 {
		t.Fatalf("agy %v relays %v\n%s", agy, relays, out())
	}
	cmd.Process.Kill() // no chance to clean up
	cmd.Wait()
	for _, pid := range append(agy, relays...) {
		waitFor(t, "the process to be gone after the proxy was killed", func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
	}
}

func TestACPManagedStartup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "--watch-stdin")
	cmd.Env = append(os.Environ(), "FAKE_PROXY_MAIN=1", "AGY_PROXY_BACKEND=acp",
		"AGY_PROXY_HOST=127.0.0.1", "AGY_PROXY_PORT=0", "AGY_PROXY_TOKEN=tok")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			in.Close()
			cmd.Wait()
		}
	}()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || port < 1 || port > 65535 {
		t.Fatalf("expected listening port on first stdout line, got %q", line)
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

const catalogUpdate = "<system-update>\nThe Code Mode tool catalog has changed.\n\nNew tools are available:\n- example-catalog (2 tools)\n</system-update>"

// OpenCode puts a <system-update> user message after the tool results when its tool catalog
// changed. That is not a new request: the turn waiting on the results goes on, and the model
// gets the notice with the last result. (Before, the turn was killed and started over.)
func TestACPSystemUpdateAfterToolResultsDoesNotAbandonTheTurn(t *testing.T) {
	for _, c := range []struct{ name, calls string }{
		{"one call", `alpha|{"n":1}`},
		{"two calls answered together", `alpha|{"n":1};;alpha|{"n":2}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			logs := captureLog(t)
			e := startACP(t)
			msgs := um("MODE:tool <<" + c.calls + ">>")
			r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
			if r1.finish != "tool_calls" {
				t.Fatalf("%+v", r1)
			}
			next := "[" + msgs + "," + assistantCalls(r1.calls)
			for _, call := range r1.calls {
				next += "," + toolJSON(call.id, "A"+toStr(get(mustParse(t, call.args), "n")))
			}
			next += "," + `{"role":"user","content":` + stringify(catalogUpdate) + `}]`
			r2 := parseReply(t, e.post("k", body(next, toolsA)))
			// the notice reaches the model once, right after one of the results
			if r2.finish != "stop" || strings.Count(r2.text, "<system-update>") != 1 || !strings.Contains(r2.text, "The Code Mode tool catalog has changed.") ||
				!strings.Contains(r2.text, "A1") || len(r1.calls) == 2 && !strings.Contains(r2.text, "A2") ||
				!strings.Contains(r2.text, "A1\n\n<system-update>") && !strings.Contains(r2.text, "A2\n\n<system-update>") {
				t.Errorf("second response: %q", r2.text)
			}
			if strings.Contains(logs(), "killing abandoned") || e.count("EV cancel") != 0 || len(e.in("session/new")) != 1 || len(e.in("session/prompt")) != 1 {
				t.Errorf("the turn must go on: %q\n%s", logs(), strings.Join(e.lines(), "\n"))
			}
			// the notice is part of the history now: the next turn sends only what is new
			a1 := am(r2.text)
			e.post("k", body(next[:len(next)-1]+","+a1+","+um("MODE:echo <<fine>>")+"]", toolsA))
			if p := promptTexts(e); len(p) != 2 || strings.Contains(p[1], "system-update") || len(e.in("session/new")) != 1 {
				t.Errorf("next turn %q", p)
			}
		})
	}
}

// A user message after the tool results is a new request: the waiting turn is stopped, the
// log says which one (an ACP turn has no pid), and the second request resumes the same
// session with only the tool result and the new user message.
func TestACPRealUserMessageAfterToolResultsAbandonsTheTurn(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	msgs := um("MODE:tool <<alpha|{}>>")
	r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
	r2 := parseReply(t, e.post("k", body("["+msgs+","+assistantCalls(r1.calls)+","+toolJSON(r1.calls[0].id, "R")+","+um("again")+"]", toolsA)))
	if r2.finish != "stop" || r2.text != "ok" || !strings.Contains(logs(), "killing abandoned run acp fake-1: reason=followed_by_user ") || strings.Contains(logs(), "run 0") {
		t.Errorf("%+v %q", r2, logs())
	}
	e.waitLog("EV cancel fake-1")
	if ns := e.in("session/new"); len(ns) != 1 {
		t.Errorf("expected 1 session/new (same session), got %d\nlogs:\n%s", len(ns), logs())
	}
	if pts := promptTexts(e); len(pts) != 2 || !strings.Contains(pts[1], "R") || !strings.Contains(pts[1], "again") || strings.Contains(pts[1], "MODE:tool") {
		t.Errorf("expected second prompt to contain only tool result and \"again\", got %q", pts)
	}
}

// The same for print mode (the code is shared): the answer carries the notice.
func TestPrintModeResumeAnswersWithTheNoticeAfterTheLastResult(t *testing.T) {
	ts := testServer(t)
	r, _ := newTestRun()
	a := &parked{id: "a", rpcID: 1.0, sent: true, reply: make(chan obj, 1)}
	b := &parked{id: "b", rpcID: 2.0, sent: true, reply: make(chan obj, 1)}
	mu.Lock()
	r.awaiting = []*parked{a, b}
	runsByCall["a"], runsByCall["b"] = r, r
	mu.Unlock()
	hangUp := fireChat(ts, body("["+um("x")+","+assistantCalls([]queuedCall{{"a", "f", "{}"}, {"b", "f", "{}"}})+","+toolJSON("a", "RA")+","+toolJSON("b", "RB")+","+`{"role":"user","content":"<system-update>\nnew tools\n</system-update>"}]`, ""))
	defer hangUp()
	if got, w := reply(a), `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"RA"}]}}`; got != w {
		t.Errorf("a: %s", got)
	}
	if got, w := reply(b), `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"RB\n\n<system-update>\nnew tools\n</system-update>"}]}}`; got != w {
		t.Errorf("b: %s", got)
	}
	if isDone(r) {
		t.Error("the run was killed")
	}
	mu.Lock()
	r.kill("")
	mu.Unlock()
}

// On shutdown the schema directories agy made for this proxy's server names are removed;
// one that was there before, and other servers', stay.
func TestACPShutdownRemovesOnlyTheCacheDirectoriesItCreated(t *testing.T) {
	e := startACP(t)
	for _, d := range []string{"opencode", "sample-server", "ocb1"} { // ocb1 is somebody else's leftover
		os.Mkdir(filepath.Join(e.mcp, d), 0o755)
	}
	for _, k := range []string{"a", "b", "c"} {
		e.post(k, body("["+um("MODE:echo <<x>>")+"]", toolsA))
	}
	ents, _ := os.ReadDir(e.mcp)
	var before []string
	for _, en := range ents {
		before = append(before, en.Name())
	}
	if strings.Join(before, ",") != "ocb0,ocb1,ocb2,opencode,sample-server" {
		t.Fatalf("directories while running: %v", before)
	}
	acpShutdown()
	ents, _ = os.ReadDir(e.mcp)
	var after []string
	for _, en := range ents {
		after = append(after, en.Name())
	}
	if strings.Join(after, ",") != "ocb1,opencode,sample-server" {
		t.Errorf("after shutdown: %v", after)
	}
}

// The plugin reads the managed bridge's stderr. If the host dies without stopping it,
// the next log line hits a closed pipe; the bridge must not die of SIGPIPE before it
// has shut agy down on stdin EOF.
func TestACPManagedBridgeSurvivesClosedStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGPIPE on Windows")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "--watch-stdin")
	cmd.Env = append(os.Environ(), "FAKE_PROXY_MAIN=1", "AGY_PROXY_BACKEND=acp",
		"AGY_PROXY_HOST=127.0.0.1", "AGY_PROXY_PORT=0", "AGY_PROXY_TOKEN=tok")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	errp, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	errp.Close() // the host is gone: stderr has no reader any more
	// an unauthenticated POST makes the bridge log a refusal to stderr
	resp, err := http.Post("http://127.0.0.1:"+strings.TrimSpace(line)+"/v1/chat/completions", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("bridge gone after logging to a closed stderr: %v", err)
	}
	resp.Body.Close()
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("want a clean exit on stdin EOF, got %v", err)
	}
}

func TestACPLeanRefreshChangedTools(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")
	u1, a1 := um("MODE:echo <<one>>"), am("one")
	changed := strings.Replace(toolsA, `"number"`, `"string"`, 1)
	e.post("k", body("["+u1+"]", toolsA))
	r := parseReply(t, e.post("k", body("["+u1+","+a1+","+um("MODE:echo <<two>>")+"]", changed)))
	if r.text != "two" || len(e.in("session/new")) != 1 || len(e.in("session/resume")) != 1 {
		t.Fatalf("refresh: response=%q new=%d resume=%d", r.text, len(e.in("session/new")), len(e.in("session/resume")))
	}
	p := e.in("session/resume")[0]
	if get(p, "sessionId") != "fake-1" {
		t.Errorf("wrong session: %v", p)
	}
	first := get(get(e.in("session/new")[0], "mcpServers").([]any)[0], "name")
	next := get(get(p, "mcpServers").([]any)[0], "name")
	if first == next {
		t.Errorf("slot reused: %v", next)
	}
	app := toStr(get(get(get(get(p, "_meta"), "antigravity"), "systemPrompt"), "append"))
	if !strings.Contains(app, `"x":{"type":"string"}`) || !strings.Contains(app, "Use only the MCP server named "+strconv.Quote(toStr(next))) {
		t.Errorf("append: %s", app)
	}
	if texts := promptTexts(e); len(texts) != 2 || strings.Contains(texts[1], "Assistant: one") {
		t.Errorf("delta: %v", texts)
	}
}

func TestACPLeanRefreshNewToolRelay(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
	u1 := um("MODE:echo <<one>>")
	e.post("k", body("["+u1+"]", toolsA))
	changed := strings.Replace(toolsA, `"alpha"`, `"beta"`, 1)
	u2 := um("MODE:tool <<beta|{}>>")
	history := "[" + u1 + "," + am("one") + "," + u2 + "]"
	r := parseReply(t, e.post("k", body(history, changed)))
	if len(e.in("session/new")) != 1 || len(e.in("session/resume")) != 1 {
		t.Fatalf("new=%d resume=%d", len(e.in("session/new")), len(e.in("session/resume")))
	}
	if len(r.calls) != 1 || r.calls[0].name != "beta" {
		t.Fatalf("calls: %+v", r.calls)
	}
	history = "[" + u1 + "," + am("one") + "," + u2 + "," + assistantCalls(r.calls) + "," + toolJSON(r.calls[0].id, "relay-ok") + "]"
	r = parseReply(t, e.post("k", body(history, changed)))
	if r.text != "[relay-ok]" {
		t.Errorf("result: %+v", r)
	}
}

func TestACPLeanRefreshFailureReplays(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_RESUME_FAIL", "all")
	u1 := um("first")
	e.post("k", body("["+u1+"]", toolsA))
	changed := strings.Replace(toolsA, `"number"`, `"string"`, 1)
	e.post("k", body("["+u1+","+am("ok")+","+um("second")+"]", changed))
	if len(e.in("session/new")) != 2 || len(e.in("session/resume")) != 1 || len(e.in("session/load")) != 1 {
		t.Fatalf("new=%d resume=%d load=%d", len(e.in("session/new")), len(e.in("session/resume")), len(e.in("session/load")))
	}
	resumedServer := get(e.in("session/resume")[0], "mcpServers").([]any)[0]
	newServer := get(e.in("session/new")[1], "mcpServers").([]any)[0]
	if get(resumedServer, "name") == get(newServer, "name") {
		t.Errorf("fallback reused slot: %s / %s", stringify(resumedServer), stringify(newServer))
	}
	if !strings.Contains(logs(), "reason=tools_refresh_failed") {
		t.Errorf("logs: %s", logs())
	}
	if texts := promptTexts(e); len(texts) != 2 || !strings.Contains(texts[1], "User: first\n\nAssistant: ok\n\nUser: second") {
		t.Errorf("prompt: %v", texts)
	}
}

func TestACPLeanRefreshRejectsOldRelay(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
	u1 := um("first")
	e.post("k", body("["+u1+"]", toolsA))
	srv := get(e.in("session/new")[0], "mcpServers").([]any)[0]
	var oldID string
	for _, kv := range get(srv, "env").([]any) {
		if get(kv, "name") == "AGY_BRIDGE_ID" {
			oldID = toStr(get(kv, "value"))
		}
	}
	changed := strings.Replace(toolsA, `"alpha"`, `"beta"`, 1)
	r := parseReply(t, e.post("k", body("["+u1+","+am("ok")+","+um("MODE:tool OLD_SLOT:ocb0 <<beta|{}>>")+"]", changed)))
	if len(e.in("session/new")) != 1 || len(e.in("session/resume")) != 1 {
		t.Fatalf("refresh missing")
	}
	if len(r.calls) != 0 || r.text != "[rejected]" || e.count("EV calling beta") != 0 {
		t.Errorf("old slot accepted: %+v", r)
	}
	code, _, _ := do(t, e.ts, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "Authorization", "Bearer tok", "X-Agy-Bridge", oldID)
	if code != http.StatusNotFound {
		t.Errorf("old bridge status %d", code)
	}
}

func TestACPLeanRefreshModelFailureFallsBack(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_SET_MODEL_FAIL_FOR", "gemini-4-hydrogen-low")
	u1 := um("first")
	e.post("k", body("["+u1+"]", toolsA))
	changed := strings.Replace(toolsA, `"number"`, `"string"`, 1)
	req := body("["+u1+","+am("ok")+","+um("second")+"]", changed)
	req = strings.Replace(req, `{"stream":true`, `{"model":"gemini-4-hydrogen-low","stream":true`, 1)
	e.post("k", req)
	if len(e.in("session/new")) != 2 || !strings.Contains(logs(), "reason=tools_refresh_failed") {
		t.Errorf("expected fallback after model failure: new=%d logs=%s", len(e.in("session/new")), logs())
	}
}

func TestACPLeanChangedToolsStillResumeWaiting(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")
	u := um("MODE:tool <<alpha|{}>>")
	first := parseReply(t, e.post("k", body("["+u+"]", toolsA)))
	if len(first.calls) != 1 {
		t.Fatalf("calls: %+v", first)
	}
	changed := strings.Replace(toolsA, `"alpha"`, `"beta"`, 1)
	history := "[" + u + "," + assistantCalls(first.calls) + "," + toolJSON(first.calls[0].id, "old-result") + "]"
	reply := parseReply(t, e.post("k", body(history, changed)))
	if reply.text != "[old-result]" || len(e.in("session/resume")) != 0 || len(e.in("session/new")) != 1 {
		t.Errorf("waiting turn was not resumed: %+v", reply)
	}
}

func TestACPLeanRefreshFallbackExhaustsSlots(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_RESUME_FAIL", "all")
	acpSlots = 2
	u := um("first")
	e.post("k", body("["+u+"]", toolsA))
	changed := strings.Replace(toolsA, `"number"`, `"string"`, 1)
	r := parseReply(t, e.post("k", body("["+u+","+am("ok")+","+um("second")+"]", changed)))
	if r.text != "ok" || e.count("EV start") != 2 || len(e.in("session/new")) != 2 || len(e.in("session/resume")) != 1 {
		t.Errorf("fallback with slot exhaustion: %+v, starts=%d", r, e.count("EV start"))
	}
}

func TestACPLeanRefreshAfterChildExit(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")
	u1 := um("first")
	e.post("k", body("["+u1+"]", toolsA))
	e.post("k", body("["+u1+","+am("ok")+","+um("MODE:die")+"]", toolsA))
	changed := strings.Replace(toolsA, `"number"`, `"string"`, 1)
	u2 := um("second")
	r := parseReply(t, e.post("k", body("["+u1+","+am("ok")+","+u2+"]", changed)))
	if r.text != "ok" || len(e.in("session/new")) != 1 || len(e.in("session/resume")) != 1 {
		t.Fatalf("reopen refresh: %+v new=%d resume=%d", r, len(e.in("session/new")), len(e.in("session/resume")))
	}
	e.post("k", body("["+u1+","+am("ok")+","+u2+","+am("ok")+","+um("third")+"]", changed))
	if len(e.in("session/resume")) != 1 || len(e.in("session/new")) != 1 {
		t.Errorf("updated tools key was not retained")
	}
}
