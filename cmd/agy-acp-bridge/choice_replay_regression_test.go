package main

import (
	"strings"
	"testing"
)

func TestExplicitToolChoiceNone(t *testing.T) {
	for _, choice := range []struct{ name, value string }{
		{"none", `"none"`}, {"auto", `"auto"`}, {"absent", ""},
		{"required", `"required"`}, {"named", `{"type":"function","function":{"name":"alpha"}}`},
	} {
		t.Run(choice.name, func(t *testing.T) {
			e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
			req := body("["+um("prior")+","+am("answer")+","+um("MODE:tool <<alpha|{}>> Please summarize.")+"]", toolsA)
			if choice.value != "" {
				req = strings.TrimSuffix(req, "}") + `,"tool_choice":` + choice.value + `}`
			}
			r := parseReply(t, e.post("choice", req))
			if choice.name == "none" && (len(r.calls) != 0 || r.finish != "stop") {
				t.Fatalf("none exposed calls: %+v", r)
			}
			if choice.name != "none" && len(r.calls) != 1 {
				t.Fatalf("%q must allow calls: %+v", choice.name, r)
			}
		})
	}
}

func TestChoiceNoneResumesWithoutSendingQueuedCalls(t *testing.T) {
	r, _ := newTestRun()
	sent := &parked{id: "choice-sent", rpcID: 1, reply: make(chan obj, 1), sent: true}
	queued := &parked{id: "choice-queued", rpcID: 2, reply: make(chan obj, 1)}
	s := newSink(true, "next", 1, "m")
	mu.Lock()
	r.sink = nil
	r.awaiting = []*parked{sent, queued}
	r.queued = []queuedCall{{queued.id, "alpha", "{}"}}
	runsByCall[sent.id], runsByCall[queued.id] = r, r
	mu.Unlock()
	defer func() {
		mu.Lock()
		r.kill("")
		mu.Unlock()
	}()
	dispatchChat(obj{{"tool_choice", "none"}}, []any{toolMsg(sent.id, "RESULT")}, "m", "", true, s)
	if got := reply(sent); !strings.Contains(got, "RESULT") {
		t.Errorf("pending result not delivered: %s", got)
	}
	if got := reply(queued); !strings.Contains(got, noToolsNote) {
		t.Errorf("queued call not refused: %s", got)
	}
	if got := text(s); strings.Contains(got, "tool_calls") {
		t.Errorf("queued call exposed: %s", got)
	}
}

func TestACPChoiceNoneDeliversLiveResults(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
	user := um("MODE:tool <<alpha|{}>>")
	first := parseReply(t, e.post("live", body("["+user+"]", toolsA)))
	if len(first.calls) != 1 {
		t.Fatalf("first response: %+v", first)
	}
	history := "[" + user + "," + assistantCalls(first.calls) + "," + toolJSON(first.calls[0].id, "live-result") + "]"
	req := strings.TrimSuffix(body(history, toolsA), "}") + `,"tool_choice":"none"}`
	second := parseReply(t, e.post("live", req))
	if second.finish != "stop" || len(second.calls) != 0 || !strings.Contains(second.text, "live-result") {
		t.Fatalf("resumed response: %+v", second)
	}
	if len(e.in("session/new")) != 1 || len(e.in("session/prompt")) != 1 {
		t.Fatal("live turn was not resumed")
	}
}

func TestParallelReplayWithoutIDsKeepsLegacyText(t *testing.T) {
	msgs := []any{
		mustParse(t, `{"role":"assistant","tool_calls":[{"function":{"name":"alpha","arguments":"{\"x\":1}"}},{"function":{"name":"alpha","arguments":"{\"x\":2}"}}]}`),
		mustParse(t, `{"role":"tool","content":"red"}`),
	}
	want := "Assistant called tool alpha with {\"x\":1}\n\nAssistant called tool alpha with {\"x\":2}\n\nTool result: red"
	if got := buildPrompt(msgs, false, false); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestACPForkReplayParallelCallIDs(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
	calls := []queuedCall{{"id-first", "alpha", `{"x":1}`}, {"id-second", "alpha", `{"x":2}`}}
	for _, ids := range [][]string{{"id-first", "id-second"}, {"id-second", "id-first"}} {
		history := "[" + strings.Join([]string{um("Look up each input"), assistantCalls(calls), toolJSON(ids[0], "red"), toolJSON(ids[1], "blue"), am("checks complete"), um("MODE:echo <<continue>>")}, ",") + "]"
		if r := parseReply(t, e.post("fork-"+ids[0], body(history, toolsA))); r.finish != "stop" {
			t.Fatalf("response: %+v", r)
		}
	}
	ps := promptTexts(e)
	if len(ps) != 2 {
		t.Fatalf("got %d prompts", len(ps))
	}
	for i, p := range ps {
		for _, part := range []string{
			`Assistant called tool alpha with {"x":1} [call id: id-first]`,
			`Assistant called tool alpha with {"x":2} [call id: id-second]`,
		} {
			if !strings.Contains(p, part) {
				t.Errorf("prompt %d missing call mapping %q", i, part)
			}
		}
		ids := [][]string{{"id-first", "id-second"}, {"id-second", "id-first"}}[i]
		for j, color := range []string{"red", "blue"} {
			want := "Tool result: [call id: " + ids[j] + "] " + color
			if !strings.Contains(p, want) {
				t.Errorf("prompt %d missing result mapping %q", i, want)
			}
		}
	}
}
