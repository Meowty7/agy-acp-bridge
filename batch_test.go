package main

// Parallel tool calls of one model step, and the arguments agy adds to calls.

import (
	"strings"
	"testing"
	"time"
)

const toolsSum = `[{"type":"function","function":{"name":"alpha","description":"d","parameters":{"type":"object","properties":{"x":{"type":"number"}},"additionalProperties":false}}},` +
	`{"type":"function","function":{"name":"own","description":"d","parameters":{"type":"object","properties":{"toolSummary":{"type":"string"}}}}}]`

func setBatchMax(t *testing.T, d time.Duration) {
	t.Helper()
	mu.Lock()
	saved := callBatchMax
	callBatchMax = d
	mu.Unlock()
	t.Cleanup(func() { mu.Lock(); callBatchMax = saved; mu.Unlock() })
}

// staggered is a step with three calls made the way real agy makes them: announced 250 ms
// apart, each reaching /mcp 400 ms after its announcement. The second arrives 250 ms after
// the first, the third 500 ms: both outside callBatch.
const staggered = `MODE:tool STAGGER:250,400 <<alpha|{"x":1};;alpha|{"x":2};;alpha|{"x":3}>>`

func TestACPStaggeredCallsOfOneStepGoToOpenCodeInOneResponse(t *testing.T) {
	e := startACP(t)
	msgs := um(staggered)
	r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 3 {
		t.Fatalf("want the three calls in one response, got %d: %+v", len(r1.calls), r1.calls)
	}
	for i, c := range r1.calls {
		if c.name != "alpha" || c.args != `{"x":`+string(rune('1'+i))+`}` {
			t.Errorf("call %d: %+v", i, c)
		}
	}
	if !strings.Contains(r1.raw, `"index":2`) {
		t.Errorf("the calls must be one tool_calls delta with an index each:\n%s", r1.raw)
	}
	if e.count("EV result") != 0 {
		t.Errorf("no call may be answered before OpenCode has run it:\n%s", strings.Join(e.lines(), "\n"))
	}
	results := ""
	for i, c := range r1.calls {
		results += "," + toolJSON(c.id, "r"+string(rune('1'+i)))
	}
	r2 := parseReply(t, e.post("k", body("["+msgs+","+assistantCalls(r1.calls)+results+"]", toolsA)))
	if r2.text != "[r1|r2|r3]" || r2.finish != "stop" {
		t.Errorf("the results must reach agy together and the turn end: %+v", r2)
	}
	if n := len(e.in("session/prompt")); n != 1 {
		t.Errorf("%d prompts for one turn", n)
	}
}

// With the wait switched off the same step takes one response per call: what the proxy
// did before, and what a backend without announcements still does.
func TestACPBatchMaxZeroKeepsTheShortBatchWindowOnly(t *testing.T) {
	setBatchMax(t, 0)
	e := startACP(t)
	msgs := um(staggered)
	r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 1 || r1.calls[0].args != `{"x":1}` {
		t.Fatalf("first response: %+v", r1.calls)
	}
	hist := "[" + msgs
	all, got := r1.calls, r1.calls
	for round := 0; round < 3 && len(all) < 3; round++ {
		time.Sleep(600 * time.Millisecond) // the later calls arrive while OpenCode runs this one
		hist += "," + assistantCalls(got)
		for _, c := range got {
			hist += "," + toolJSON(c.id, "r")
		}
		r := parseReply(t, e.post("k", body(hist+"]", toolsA)))
		if r.finish != "tool_calls" {
			t.Fatalf("round %d: %+v", round, r)
		}
		got = r.calls
		all = append(all, got...)
	}
	if len(all) != 3 {
		t.Fatalf("calls %+v", all)
	}
	hist += "," + assistantCalls(got)
	for _, c := range got {
		hist += "," + toolJSON(c.id, "r")
	}
	if r := parseReply(t, e.post("k", body(hist+"]", toolsA))); r.text != "[r|r|r]" {
		t.Errorf("last response: %+v", r)
	}
}

func TestACPBatchWaitsNoLongerThanTheCapForACallThatNeverComes(t *testing.T) {
	setBatchMax(t, 500*time.Millisecond)
	e := startACP(t)
	msgs := um(`MODE:tool GHOST <<alpha|{"x":1}>>`)
	start := time.Now()
	r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsA)))
	took := time.Since(start)
	if r1.finish != "tool_calls" || len(r1.calls) != 1 {
		t.Fatalf("first response: %+v", r1)
	}
	if took < 450*time.Millisecond || took > 3*time.Second {
		t.Errorf("the response took %v: it should wait about 500 ms for the announced call and then go", took)
	}
	// the announcement is too old to count now: the next batch must not wait for it again
	r2 := parseReply(t, e.post("k", body("["+msgs+","+assistantCalls(r1.calls)+","+toolJSON(r1.calls[0].id, "A")+"]", toolsA)))
	if r2.text != "[A]" {
		t.Errorf("second response: %+v", r2)
	}
}

func TestASingleCallIsNotHeldBack(t *testing.T) {
	e := startACP(t)
	e.post("warm", body("["+um("MODE:echo <<hi>>")+"]", toolsA)) // the child is started
	start := time.Now()
	r1 := parseReply(t, e.post("k", body("["+um(`MODE:tool <<alpha|{"x":1}>>`)+"]", toolsA)))
	if took := time.Since(start); len(r1.calls) != 1 || took > 2*time.Second {
		t.Errorf("one call, announced and made at once, took %v: %+v", took, r1.calls)
	}
}

func TestAnnouncedCallsAreCountedNotMatched(t *testing.T) {
	setBatchMax(t, time.Minute)
	r := &run{}
	if r.moreComing() {
		t.Error("nothing announced")
	}
	r.announce("")
	r.announce("a")
	r.announce("a") // a later update of the same call
	r.announce("b")
	r.announce("c")
	if len(r.expect) != 3 {
		t.Fatalf("expect %+v", r.expect)
	}
	r.settle("b") // failed or declined before it was made
	r.arrived()
	if !r.moreComing() {
		t.Error("one of three is still on its way")
	}
	r.arrived()
	r.arrived() // a call nobody announced
	if r.moreComing() || len(r.expect) != 0 {
		t.Errorf("all arrived: %+v", r.expect)
	}
	r.announce("a") // an update of a call that has arrived already
	if r.moreComing() {
		t.Error("a call counts once")
	}
	r.announce("d")
	r.expect[0].at = time.Now().Add(-2 * time.Minute)
	if r.moreComing() {
		t.Error("an announcement older than the cap no longer holds a batch")
	}
}

func TestAgyOwnArgumentsAreTakenOutOfACall(t *testing.T) {
	tools := mustParse(t, toolsSum).([]any)
	var fns []any
	for _, tl := range tools {
		fns = append(fns, get(tl, "function"))
	}
	for _, c := range []struct{ name, in, want string }{
		{"alpha", `{"x":1,"toolSummary":"Reading x"}`, `{"x":1}`},
		{"alpha", `{"toolAction":"Reading","x":1,"waitForPreviousTools":true,"toolSummary":"s"}`, `{"x":1}`},
		{"alpha", `{"x":1}`, `{"x":1}`},
		{"own", `{"toolSummary":"mine","toolAction":"a"}`, `{"toolSummary":"mine"}`}, // declared by the tool itself
		{"unknown", `{"toolSummary":"s","y":2}`, `{"y":2}`},
	} {
		if got := stringify(stripAgyArgs(fns, c.name, mustParse(t, c.in))); got != c.want {
			t.Errorf("%s %s: got %s, want %s", c.name, c.in, got, c.want)
		}
	}
	if got := stripAgyArgs(fns, "alpha", nil); got != nil {
		t.Errorf("no arguments: %v", got)
	}
}

func TestACPToolSummaryDoesNotReachOpenCode(t *testing.T) {
	e := startACP(t)
	msgs := um(`MODE:tool <<alpha|{"x":1,"toolSummary":"Running alpha"};;own|{"toolSummary":"kept"}>>`)
	r1 := parseReply(t, e.post("k", body("["+msgs+"]", toolsSum)))
	if len(r1.calls) != 2 {
		t.Fatalf("calls %+v", r1.calls)
	}
	for _, c := range r1.calls {
		if want := map[any]string{"alpha": `{"x":1}`, "own": `{"toolSummary":"kept"}`}[c.name]; c.args != want {
			t.Errorf("%v: arguments %s, want %s", c.name, c.args, want)
		}
	}
}

func TestACPPolicyAsksForParallelCalls(t *testing.T) {
	with, without := acpIntro(true), acpIntro(false)
	if !strings.Contains(with, "parallel tool calls in the same step") || !strings.Contains(with, "wide range") {
		t.Errorf("the tool policy must ask for batched work:\n%s", with)
	}
	if strings.Contains(without, "parallel") {
		t.Errorf("no tools, no tool policy:\n%s", without)
	}
	if len(acpBatchPolicy) > 320 {
		t.Errorf("the batching text is %d bytes: it is sent with every session, keep it short", len(acpBatchPolicy))
	}
}
