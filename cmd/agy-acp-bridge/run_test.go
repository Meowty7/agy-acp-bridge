package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	toon "github.com/toon-format/toon-go"
)

func TestTOONLiveLogging(t *testing.T) {
	const rows = `[{"ticket_id":1,"assigned_department":"unique_secret_value"},{"ticket_id":2,"assigned_department":"support"},{"ticket_id":3,"assigned_department":"sales"}]`
	const encoded = "TOON:\n[3]{assigned_department,ticket_id}:\n  unique_secret_value,1\n  support,2\n  sales,3"
	for _, tc := range []struct {
		name, allowed, input, want string
	}{
		{"converted", "lookup", rows, fmt.Sprintf("toon live json=%d toon=%d\n", len(rows), len(encoded))},
		{"not convertible", "lookup", `[{"x":1},{"x":2}]`, ""},
		{"disabled", "", rows, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AGY_PROXY_TOON_TOOLS", tc.allowed)
			var logs bytes.Buffer
			logMu.Lock()
			old := logOut
			logOut = &logs
			logMu.Unlock()
			t.Cleanup(func() {
				logMu.Lock()
				logOut = old
				logMu.Unlock()
			})
			p := &parked{tool: "lookup", toonTextBytes: len(tc.input)}
			body := obj{{"result", obj{{"content", []any{obj{{"type", "text"}, {"text", tc.input}}}}}}}
			p.formatResult(body, "test-session")
			if got := logs.String(); got != tc.want {
				t.Errorf("log = %q, want %q", got, tc.want)
			}
			if strings.Contains(logs.String(), "unique_secret_value") {
				t.Error("log contains result content")
			}
		})
	}
}

func newTestRun() (*run, *sink) {
	s := newSink(true, "id", 1, "m")
	r := &run{sink: s, snap: map[string]*string{}}
	s.run = r
	return r, s
}

func text(s *sink) string {
	mu.Lock()
	defer mu.Unlock()
	return strings.Join(s.chunks, "")
}

func isDone(r *run) bool {
	mu.Lock()
	defer mu.Unlock()
	return r.done
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		mu.Lock()
		ok := cond()
		mu.Unlock()
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func toolMsg(id, content string) any {
	return obj{{"role", "tool"}, {"tool_call_id", id}, {"content", content}}
}

func reply(p *parked) string {
	select {
	case s := <-p.reply:
		return stringify(s)
	case <-time.After(2 * time.Second):
		return "<no reply>"
	}
}

const (
	usageLast   = `{"input_tokens":100,"output_tokens":5,"cache_read_tokens":50}`
	usageResult = `{"input_tokens":7,"output_tokens":8,"cache_read_tokens":9}`
	// toUsage of the two above, as proxy.mjs maps them
	usageLastOut   = `"usage":{"prompt_tokens":150,"completion_tokens":5,"total_tokens":155,"prompt_tokens_details":{"cached_tokens":50}}`
	usageResultOut = `"usage":{"prompt_tokens":16,"completion_tokens":8,"total_tokens":24,"prompt_tokens_details":{"cached_tokens":9}}`
)

// `s?.end(err, run.lastUsage || usage)`: the last model step's figures win over the result's.
func TestFinishReportsLastStepUsageBeforeResultUsage(t *testing.T) {
	for _, c := range []struct {
		name         string
		last, result string
		err          string
		want         string // "" = no usage chunk
	}{
		{"last step wins", usageLast, usageResult, "", usageLastOut},
		{"result when no step reported", "null", usageResult, "", usageResultOut},
		{"neither", "null", "null", "", ""},
		{"error still carries usage", "null", usageResult, "boom", usageResultOut},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s := newTestRun()
			r.lastUsage = mustParse(t, c.last)
			mu.Lock()
			r.finish(c.err, mustParse(t, c.result))
			mu.Unlock()
			got := text(s)
			if c.want == "" && strings.Contains(got, `"usage"`) || c.want != "" && !strings.Contains(got, c.want) {
				t.Errorf("want usage %q in %s", c.want, got)
			}
			if (c.err != "") != strings.Contains(got, "[agy error: boom]") {
				t.Errorf("error text: %s", got)
			}
			if !strings.HasSuffix(got, "data: [DONE]\n\n") || !s.ended {
				t.Errorf("stream not closed: %s", got)
			}
		})
	}
	t.Run("non-streaming without usage", func(t *testing.T) {
		s := newSink(false, "id", 1, "m")
		r := &run{sink: s, snap: map[string]*string{}}
		mu.Lock()
		r.finish("", nil)
		mu.Unlock()
		if !strings.Contains(s.body, `"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}`) {
			t.Error(s.body)
		}
	})
}

func TestFinishCommitsTheConversationOnlyOnSuccess(t *testing.T) {
	sessions, sessionOrder = map[string][]conv{}, nil
	for _, err := range []string{"boom", ""} {
		r, _ := newTestRun()
		r.opts = startOpts{key: "k", model: "m", sys: "sys"}
		r.convID, r.msgs = "c1", []any{obj{{"role", "user"}, {"content", "hi"}}}
		mu.Lock()
		r.finish(err, nil)
		n := len(sessions["k"])
		mu.Unlock()
		if want := map[string]int{"boom": 0, "": 1}[err]; n != want {
			t.Errorf("after finish(%q): %d conversations stored, want %d", err, n, want)
		}
	}
}

// A timer that already fired but lost the race for the lock must not kill a run that was
// touched (or finished) in the meantime.
func TestStaleIdleTimerCannotKillATouchedRun(t *testing.T) {
	saved := runTTL
	defer func() { runTTL = saved }()
	r, _ := newTestRun()
	runTTL = 20
	mu.Lock()
	r.touch()
	time.Sleep(60 * time.Millisecond) // the callback has fired and is waiting for mu
	runTTL = 60000
	r.touch() // new generation
	mu.Unlock()
	time.Sleep(60 * time.Millisecond)
	if isDone(r) {
		t.Fatal("a stale timer stopped the run")
	}
	mu.Lock()
	r.kill("")
	mu.Unlock()
}

func TestIdleRunIsStoppedAndTheClientTold(t *testing.T) {
	logs := captureLog(t)
	saved := runTTL
	defer func() { runTTL = saved }()
	runTTL = 20
	r, s := newTestRun()
	mu.Lock()
	r.touch()
	mu.Unlock()
	waitFor(t, "idle stop", func() bool { return r.done })
	if got := text(s); !strings.Contains(got, `[agy error: no activity for 0 min, run stopped]`) || !strings.Contains(got, `"finish_reason":"stop"`) {
		t.Error(got)
	}
	if got, want := logs(), "run 0 stopped: no activity for 0 min, run stopped\n"; got != want {
		t.Errorf("log %q, want %q", got, want)
	}
}

func TestKilledRunNeverSendsItsQueuedCalls(t *testing.T) {
	r, s := newTestRun()
	p := &parked{id: "k1", rpcID: 1.0, reply: make(chan obj, 1)}
	mu.Lock()
	r.bridgeCall("alpha", obj{}, p)
	r.kill("")
	_, stillParked := runsByCall["k1"]
	mu.Unlock()
	time.Sleep(callBatch + 100*time.Millisecond)
	if stillParked || strings.Contains(text(s), "tool_calls") {
		t.Errorf("parked=%v chunks=%s", stillParked, text(s))
	}
}

func TestCallsAreBatchedAndLateCallsWaitForTheNextResponse(t *testing.T) {
	r, s1 := newTestRun()
	a, b, g := &parked{id: "a", rpcID: 1.0, reply: make(chan obj, 1)}, &parked{id: "b", rpcID: "two", reply: make(chan obj, 1)}, &parked{id: "g", rpcID: 3.0, reply: make(chan obj, 1)}
	mu.Lock()
	r.bridgeCall("alpha", mustParse(t, `{"x":1}`), a)
	mu.Unlock()
	time.Sleep(70 * time.Millisecond) // inside the 150 ms window opened by the first call
	mu.Lock()
	r.bridgeCall("beta", nil, b) // no arguments: "{}"
	mu.Unlock()
	time.Sleep(callBatch + 50*time.Millisecond)
	want := `"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"alpha","arguments":"{\"x\":1}"}},{"index":1,"id":"b","type":"function","function":{"name":"beta","arguments":"{}"}}]}`
	if got := text(s1); !strings.Contains(got, want) || !strings.Contains(got, `"finish_reason":"tool_calls"`) || !s1.ended {
		t.Fatalf("first response: %s", got)
	}

	mu.Lock()
	if r.sink != nil {
		t.Error("the response that carried the calls must be detached")
	}
	r.bridgeCall("gamma", nil, g) // arrives with no response open
	mu.Unlock()
	time.Sleep(callBatch + 120*time.Millisecond)
	mu.Lock()
	if len(r.queued) != 1 || g.sent {
		t.Errorf("late call must stay queued: queued=%d sent=%v", len(r.queued), g.sent)
	}
	s2 := newSink(true, "id2", 1, "m")
	r.resume([]any{toolMsg("a", "A"), toolMsg("b", "B")}, s2, nil)
	mu.Unlock()

	if got, w := reply(a), `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"A"}]}}`; got != w {
		t.Errorf("reply a: %s", got)
	}
	if got, w := reply(b), `{"jsonrpc":"2.0","id":"two","result":{"content":[{"type":"text","text":"B"}]}}`; got != w {
		t.Errorf("reply b: %s", got)
	}
	if got := text(s2); !strings.Contains(got, `"id":"g","type":"function","function":{"name":"gamma","arguments":"{}"}`) {
		t.Errorf("second response: %s", got)
	}
	mu.Lock()
	s3 := newSink(true, "id3", 1, "m")
	r.resume([]any{toolMsg("g", "G")}, s3, nil)
	n := len(runsByCall)
	r.kill("")
	mu.Unlock()
	if got, w := reply(g), `{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"G"}]}}`; got != w || n != 0 {
		t.Errorf("reply g: %s (%d calls still parked)", got, n)
	}
}

func TestResultWithoutAMatchingToolMessageSaysSo(t *testing.T) {
	r, _ := newTestRun()
	p := &parked{id: "p", rpcID: 1.0, sent: true, reply: make(chan obj, 1)}
	mu.Lock()
	r.awaiting = []*parked{p}
	runsByCall["p"] = r
	r.resume([]any{toolMsg("other", "x")}, newSink(true, "i", 1, "m"), nil)
	r.kill("")
	mu.Unlock()
	if got := reply(p); !strings.Contains(got, `"text":"no result"`) {
		t.Error(got)
	}
}

func TestACPToonToolResult(t *testing.T) {
	savedCap, savedReadBudget := resultCap, readBudget
	resultCap, readBudget = 8800, 10
	t.Cleanup(func() { resultCap, readBudget = savedCap, savedReadBudget })

	const rows = `[{"ticket_id":1,"assigned_department":"sales","active":true},{"ticket_id":2,"assigned_department":"support","active":false},{"ticket_id":3,"assigned_department":"sales","active":true}]`
	const encoded = "TOON:\n[3]{active,assigned_department,ticket_id}:\n  true,sales,1\n  false,support,2\n  true,sales,3"
	const note = "OpenCode note."
	unsafeNumber := strings.Replace(rows, `"ticket_id":1`, `"ticket_id":9007199254740993`, 1)
	negativeZero := strings.Replace(rows, `"ticket_id":1`, `"ticket_id":-0`, 1)
	duplicateField := strings.Replace(rows, `"ticket_id":1`, `"ticket_id":1,"ticket_id":2`, 1)
	mixedRows := strings.Replace(rows, `"ticket_id":1`, `"other_id":1`, 1)
	for _, tc := range []struct {
		name, allowed, tool, input, want string
		acp                              bool
	}{
		{"off by default", "", "lookup", rows, rows, true},
		{"uniform records", "history, lookup", "lookup", rows, encoded, true},
		{"print backend", "lookup", "lookup", rows, rows, false},
		{"file contents", "read", "read", rows, rows, true},
		{"terminal output", "bash", "bash", rows, rows, true},
		{"unlisted namespaced tool", "lookup", "filesystem_read_file", rows, rows, true},
		{"mixed records", "lookup", "lookup", mixedRows, mixedRows, true},
		{"unsafe number", "lookup", "lookup", unsafeNumber, unsafeNumber, true},
		{"negative zero", "lookup", "lookup", negativeZero, negativeZero, true},
		{"duplicate field", "lookup", "lookup", duplicateField, duplicateField, true},
		{"invalid JSON", "lookup", "lookup", rows + "partial", rows + "partial", true},
		{"not shorter", "lookup", "lookup", `[{"x":1},{"x":2}]`, `[{"x":1},{"x":2}]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AGY_PROXY_TOON_TOOLS", tc.allowed)
			r, _ := newTestRun()
			r.acp = tc.acp
			p := &parked{id: "p", rpcID: 1.0, sent: true, reply: make(chan obj, 1)}
			mu.Lock()
			r.bridgeCall(tc.tool, nil, p)
			r.queued = nil
			r.resume([]any{toolMsg("p", tc.input)}, newSink(true, "i", 1, "m"), nil, note)
			r.kill("")
			mu.Unlock()
			body := <-p.reply
			parts, _ := get(get(body, "result"), "content").([]any)
			if len(parts) != 1 || get(parts[0], "text") != tc.input+"\n\n"+note {
				t.Errorf("queued reply should stay raw until the HTTP writer formats it: %s", stringify(body))
			}
			body = p.formatResult(body, "test-session")
			parts, _ = get(get(body, "result"), "content").([]any)
			if len(parts) != 1 || get(parts[0], "text") != tc.want+"\n\n"+note {
				t.Fatalf("got %s; want %q plus note", stringify(body), tc.want)
			}
		})
	}
	t.Run("preserves folding of original", func(t *testing.T) {
		t.Setenv("AGY_PROXY_TOON_TOOLS", "lookup")
		savedCap := resultCap
		resultCap = len(rows) // The original only exceeds the cap once its note is attached.
		t.Cleanup(func() { resultCap = savedCap })
		if got := toonToolResult("lookup", rows, len(note)+2); got != rows {
			t.Fatalf("result that will be folded must stay intact: %q", got)
		}
	})
	t.Run("requires actual text", func(t *testing.T) {
		t.Setenv("AGY_PROXY_TOON_TOOLS", "lookup")
		content := []any{obj{{"type", "text"}, {"text", []any{rows}}}}
		r, _ := newTestRun()
		r.acp = true
		p := &parked{id: "p", rpcID: 1.0, sent: true, reply: make(chan obj, 1)}
		msg := obj{{"role", "tool"}, {"tool_call_id", p.id}, {"content", content}}
		mu.Lock()
		r.bridgeCall("lookup", nil, p)
		r.queued = nil
		r.resume([]any{msg}, newSink(true, "i", 1, "m"), nil)
		r.kill("")
		mu.Unlock()
		body := <-p.reply
		if p.toonTextBytes != 0 {
			t.Fatal("coerced content must not be marked for TOON formatting")
		}
		body = p.formatResult(body, "test-session")
		parts, _ := get(get(body, "result"), "content").([]any)
		if len(parts) != 1 || get(parts[0], "text") != rows {
			t.Fatalf("coerced result must stay intact: %s", stringify(body))
		}
	})
	t.Run("preserves scalar types", func(t *testing.T) {
		t.Setenv("AGY_PROXY_TOON_TOOLS", "lookup")
		input := `[{"amount_in_usd":12.5,"record, id":"001","description":"open, review","resolved":null},` +
			`{"amount_in_usd":0.125,"record, id":"","description":"a\nb","resolved":false},` +
			`{"amount_in_usd":-1.5,"record, id":"true","description":"null","resolved":true}]`
		encoded := toonToolResult("lookup", input, 0)
		if !strings.HasPrefix(encoded, "TOON:\n") {
			t.Fatalf("expected a TOON table, got %q", encoded)
		}
		var want, got any
		if err := json.Unmarshal([]byte(input), &want); err != nil {
			t.Fatal(err)
		}
		if err := toon.UnmarshalString(strings.TrimPrefix(encoded, "TOON:\n"), &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("decoded TOON = %#v; want %#v", got, want)
		}
	})
}

func TestReadBudgetNudge(t *testing.T) {
	saved := readBudget
	defer func() { readBudget = saved }()
	readBudget = 3
	nudge := "\n\n[Progress check: 3 read/search calls, no edit or shell command yet in this task. Stop exploring: make the change or run the check now, or answer with what you have.]"
	for _, c := range []struct {
		streak int
		want   string
	}{{3, nudge}, {2, ""}, {4, strings.Replace(nudge, "3 read", "4 read", 1)}} {
		r, _ := newTestRun()
		p := &parked{id: "p", rpcID: 7.0, sent: true, reply: make(chan obj, 1)}
		mu.Lock()
		r.awaiting, r.readStreak = []*parked{p}, c.streak
		runsByCall["p"] = r
		r.resume([]any{toolMsg("p", "R")}, newSink(true, "i", 1, "m"), nil)
		streak := r.readStreak
		r.kill("")
		mu.Unlock()
		want := `{"jsonrpc":"2.0","id":7,"result":{"content":[{"type":"text","text":` + stringify("R"+c.want) + `}]}}`
		if got := reply(p); got != want {
			t.Errorf("streak %d:\n got %s\nwant %s", c.streak, got, want)
		}
		if (c.want != "") != (streak == 0) {
			t.Errorf("streak %d: counter after resume = %d", c.streak, streak)
		}
	}
}

func TestReadStreakCountsReadLikeToolsInARow(t *testing.T) {
	r, _ := newTestRun()
	mu.Lock()
	defer mu.Unlock()
	defer r.kill("")
	call := func(name any) int {
		r.bridgeCall(name, nil, &parked{id: "s", reply: make(chan obj, 1)})
		return r.readStreak
	}
	got := []int{call("read"), call("grep"), call("glob"), call("webfetch"), call("websearch"), call("shell"), call("read"), call("edit"), call("read"), call(nil), call("READ")}
	if want := []int{1, 2, 3, 4, 5, 0, 1, 0, 1, 0, 0}; !equalInts(got, want) {
		t.Errorf("streaks %v, want %v", got, want)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A hang-up stops the run when the closed response is the one the run is feeding now,
// the first or a resumed one; a response the run has already left (it ended with
// tool_calls) is not the run's business any more.
func TestHangUpStopsTheRunForWhicheverResponseItIsFeeding(t *testing.T) {
	r, s1 := newTestRun()
	mu.Lock()
	r.sink = nil // s1 ended with tool_calls
	mu.Unlock()
	s1.gone()
	if isDone(r) {
		t.Error("a hang-up on a response the run had left stopped it")
	}
	s2 := newSink(true, "id2", 1, "m")
	mu.Lock()
	r.resume(nil, s2, nil)
	mu.Unlock()
	s2.gone()
	if !isDone(r) {
		t.Error("a hang-up on a resumed response must stop the run")
	}
}

// ---- runs against a stand-in agy (a shell script on PATH) ----

const stubScript = `#!/bin/sh
# printf, not echo: dash's echo (the /bin/sh of Debian and Ubuntu) expands backslashes
{ printf 'ARGS: %s\n' "$*"; printf 'CWD: %s\n' "$(pwd)"; printf 'STDIN: %s\n' "$(cat)"; } >> "$STUB_LOG"
case "$STUB_MODE" in
hang) exec sleep 30 ;;
multi) # one answer and one result per user event
  echo '{"event":"init","conversation_id":"conv-new"}'
  n=$(grep -c '"event":"user"' "$STUB_LOG"); i=1
  while [ "$i" -le "$n" ]; do
    echo '{"step_update":{"step_type":"agent_response","text_delta":"reply '"$i"'"}}'
    echo '{"event":"result","result":{"status":"OK"}}'
    i=$((i+1))
  done
  exit 0 ;;
esac
case "$*" in
*--conversation*)
  case "$STUB_MODE" in
  resume-ok)
    echo '{"event":"init","conversation_id":"conv-new"}'
    echo '{"step_update":{"step_type":"agent_response","text_delta":"resumed"}}'
    echo '{"event":"result","result":{"status":"OK"}}' ;;
  partial)
    echo '{"step_update":{"step_type":"agent_response","text_delta":"half"}}'
    echo '{"event":"result","result":{"status":"ERROR","error":"boom"}}' ;;
  *) echo '{"event":"result","result":{"status":"ERROR","error":"boom"}}' ;;
  esac ;;
*)
  echo '{"event":"init","conversation_id":"conv-new"}'
  echo '{"step_update":{"step_type":"agent_response","text_delta":"full replay"}}'
  echo '{"event":"result","result":{"status":"OK"}}' ;;
esac
`

func useStubAgy(t *testing.T, mode string) (log func() string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(stubScript), 0o755); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(dir, "log")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("STUB_LOG", logFile)
	t.Setenv("STUB_MODE", mode)
	return func() string { b, _ := os.ReadFile(logFile); return string(b) }
}

const agyArgs = "--print= --input-format stream-json --output-format stream-json --dangerously-skip-permissions"

func TestResumeFailureBeforeAnyOutputReplaysTheFullPrompt(t *testing.T) {
	log := useStubAgy(t, "")
	sessions, sessionOrder = map[string][]conv{}, nil
	user := obj{{"role", "user"}, {"content", "hi"}}
	mu.Lock()
	commitConv("k", "conv-old", "m", []any{user}, "sys")
	s := newSink(true, "id", 1, "m")
	startRun(startOpts{model: "m", prompt: "DELTA", fullPrompt: "FULL", sys: "sys", key: "k", convID: "conv-old", sink: s, msgs: []any{user}})
	mu.Unlock()
	waitFor(t, "the replayed run to finish", func() bool { return s.ended })

	got := text(s)
	if !strings.Contains(got, `"content":"full replay"`) || strings.Contains(got, "boom") || !strings.Contains(got, `"finish_reason":"stop"`) {
		t.Errorf("response: %s", got)
	}
	want := "ARGS: --model m --conversation conv-old " + agyArgs + "\nCWD: /tmp\nSTDIN: {\"event\":\"user\",\"message\":{\"content\":\"DELTA\"}}\n" +
		"ARGS: --model m " + agyArgs + "\nCWD: /tmp\nSTDIN: {\"event\":\"user\",\"message\":{\"content\":\"FULL\"}}\n"
	if log() != want {
		t.Errorf("agy invocations:\n got %q\nwant %q", log(), want)
	}
	mu.Lock()
	defer mu.Unlock()
	if l := sessions["k"]; len(l) != 1 || l[0].id != "conv-new" {
		t.Errorf("sessions after replay: %+v", l)
	}
}

func TestResumeFailureAfterOutputIsReportedNotReplayed(t *testing.T) {
	log := useStubAgy(t, "partial")
	sessions, sessionOrder = map[string][]conv{}, nil
	mu.Lock()
	s := newSink(true, "id", 1, "m")
	startRun(startOpts{model: "m", prompt: "DELTA", fullPrompt: "FULL", key: "k", convID: "conv-old", sink: s})
	mu.Unlock()
	waitFor(t, "the run to finish", func() bool { return s.ended })
	got := text(s)
	if !strings.Contains(got, `"content":"half"`) || !strings.Contains(got, `"content":"[agy error: boom]"`) || strings.Count(log(), "ARGS:") != 1 {
		t.Errorf("response: %s\nlog: %s", got, log())
	}
}

func TestClientHangUpStopsTheAgyProcess(t *testing.T) {
	useStubAgy(t, "hang")
	mu.Lock()
	s := newSink(true, "id", 1, "m")
	r := startRun(startOpts{model: "m", prompt: "p", sink: s})
	pid := r.pid
	mu.Unlock()
	s.gone()
	waitFor(t, "the run to be stopped", func() bool { return r.done })
	// the process gets SIGTERM; its pid disappears from the run table once it has exited
	waitFor(t, "the process to exit", func() bool { _, ok := runsByPid[pid]; return !ok })
	if strings.Contains(text(s), "agy error") {
		t.Error("a hang-up is not reported to anyone")
	}
}

func TestMissingAgyIsReportedLikeNodeDoes(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	mu.Lock()
	s := newSink(true, "id", 1, "m")
	startRun(startOpts{model: "m", prompt: "p", sink: s})
	mu.Unlock()
	waitFor(t, "the error", func() bool { return s.ended })
	if got := text(s); !strings.Contains(got, `[agy error: spawn agy ENOENT]`) {
		t.Error(got)
	}
}
