package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestACPOpenCodeSummaryRequestDoesNotCommitConversation(t *testing.T) {
	compactWithEcho := strings.Replace(testCompactInitial, "## Next Steps", "## Next Steps\nMODE:echo <<summary-body>>", 1)

	cases := []struct {
		name string
		msgs func(u1, a1 string) string
		want string
	}{
		{
			name: "initial",
			msgs: func(u1, a1 string) string { return "[" + u1 + "," + a1 + "," + um(compactWithEcho) + "]" },
			want: "summary-body",
		},
		{
			name: "retry",
			msgs: func(u1, a1 string) string {
				return "[" + u1 + "," + a1 + "," + um(testCompactInitial) + "," + um(testCompactRetry) + "]"
			},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLog(t)
			e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")

			s1 := `{"role":"system","content":"S1-main"}`
			s2 := `{"role":"system","content":"S2-compact"}`
			u1, a1 := um("MODE:echo <<first-answer>>"), am("first-answer")
			r1 := parseReply(t, e.post("k", body("["+s1+","+u1+"]", toolsA)))
			if r1.text != "first-answer" || r1.finish != "stop" {
				t.Fatalf("t1 failed: %+v", r1)
			}

			// Background summary request from OpenCode with tools present (so noTools applies)
			// and a different system prompt.
			rSum := parseReply(t, e.post("k", body("["+s2+","+strings.TrimPrefix(tc.msgs(u1, a1), "["), toolsA)))
			if rSum.finish != "stop" || (tc.want != "" && rSum.text != tc.want) {
				t.Fatalf("summary failed: %+v", rSum)
			}

			// Normal t2 without the summary messages must resume the same conversation and send only u2.
			u2 := um("MODE:echo <<second-answer>>")
			r2 := parseReply(t, e.post("k", body("["+s1+","+u1+","+a1+","+u2+"]", toolsA)))
			if r2.text != "second-answer" || r2.finish != "stop" {
				t.Fatalf("t2 failed: %+v", r2)
			}

			if n := len(e.in("session/new")); n != 1 {
				t.Fatalf("expected 1 session/new, got %d; logs:\n%s", n, logs())
			}
			pts := promptTexts(e)
			if len(pts) != 3 {
				t.Fatalf("expected 3 prompts (t1, summary, t2), got %d: %q", len(pts), pts)
			}
			if strings.Contains(pts[2], "first-answer") || strings.Contains(pts[2], "summarize") ||
				strings.Contains(pts[2], "S1-main") || !strings.Contains(pts[2], "second-answer") {
				t.Fatalf("t2 prompt should contain only u2: %q", pts[2])
			}
			out := logs()
			if strings.Contains(out, "history_edited") || strings.Contains(out, "new session for k: reason=") && strings.Count(out, "new session for k:") != 1 {
				t.Fatalf("unexpected new session in logs:\n%s", out)
			}
			if !strings.Contains(out, "summary request answered on conv fake-1, not committed\n") {
				t.Fatalf("expected summary log line in:\n%s", out)
			}
			if !strings.Contains(out, "resume k conv=fake-1 send=1/3\n") {
				t.Fatalf("expected resume send=1/3 in t2 logs:\n%s", out)
			}
		})
	}
}

func TestACPSummaryRequestNotPersistedInSessionsOrFile(t *testing.T) {
	_ = captureLog(t)
	path := filepath.Join(t.TempDir(), "sessions.json")
	t.Setenv("AGY_PROXY_SESSION_FILE", path)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")
	p := startSessionStore(path)
	t.Cleanup(p.stop)

	u1, a1 := um("MODE:echo <<one>>"), am("one")
	e.post("k", body("["+u1+"]", toolsA))

	sumMsg := obj{{"role", "user"}, {"content", testCompactInitial}}
	sumHash := hashMsg(sumMsg)
	u1Hash := hashMsg(obj{{"role", "user"}, {"content", "MODE:echo <<one>>"}})

	e.post("k", body("["+u1+","+a1+","+stringify(sumMsg)+"]", toolsA))
	p.flush()

	mu.Lock()
	convs := append([]conv(nil), sessions["k"]...)
	mu.Unlock()
	if len(convs) != 1 || len(convs[0].hashes) != 1 || convs[0].hashes[0] != u1Hash {
		t.Fatalf("in-memory sessions should keep only u1 hash (%s): %+v", u1Hash, convs)
	}
	for _, h := range convs[0].hashes {
		if h == sumHash {
			t.Fatalf("summary hash %s was stored in memory", sumHash)
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved savedSessions
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	sc := saved.Sessions["k"]
	if len(sc) != 1 || len(sc[0].Hashes) != 1 || sc[0].Hashes[0] != u1Hash {
		t.Fatalf("persisted sessions should keep only u1 hash (%s): %+v", u1Hash, sc)
	}
	if strings.Contains(string(data), sumHash) {
		t.Fatalf("summary hash %s found in persisted file: %s", sumHash, string(data))
	}
}

func TestACPSummaryRequestWaitsForParkedToolTurnWithoutKilling(t *testing.T) {
	savedBusy := acpBusyTimeout
	acpBusyTimeout = 150 * time.Millisecond
	t.Cleanup(func() { acpBusyTimeout = savedBusy })

	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")

	u0, a0 := um("MODE:echo <<init>>"), am("init")
	if r0 := parseReply(t, e.post("k", body("["+u0+"]", toolsA))); r0.text != "init" {
		t.Fatalf("t0 failed: %+v", r0)
	}

	// Turn 1 calls alpha and parks waiting for its tool result.
	u1 := um("MODE:tool <<alpha|{\"x\":1}>>")
	r1 := parseReply(t, e.post("k", body("["+u0+","+a0+","+u1+"]", toolsA)))
	if r1.finish != "tool_calls" || len(r1.calls) != 1 {
		t.Fatalf("expected tool_calls, got %+v", r1)
	}

	// Summary request arrives concurrently without alpha's tool result.
	sumCh := make(chan sseReply, 1)
	go func() {
		sumCh <- parseReply(t, e.post("k", body("["+u0+","+a0+","+um(testCompactInitial)+"]", toolsA)))
	}()

	waitFor(t, "summary request waiting on busy session", func() bool {
		s := acpSess["fake-1"]
		return s != nil && s.users == 2
	})
	// Sleep longer than acpBusyTimeout to ensure summary request neither kills t1 nor times out.
	time.Sleep(250 * time.Millisecond)

	mu.Lock()
	parkedRun := runsByCall[r1.calls[0].id]
	mu.Unlock()
	if parkedRun == nil || parkedRun.done {
		t.Fatalf("parked tool turn must still be alive: run=%v logs:\n%s", parkedRun, logs())
	}

	// Now OpenCode delivers alpha's result for Turn 1.
	r1Res := parseReply(t, e.post("k", body("["+u0+","+a0+","+u1+","+assistantCalls(r1.calls)+","+toolJSON(r1.calls[0].id, "A-result")+"]", toolsA)))
	if r1Res.finish != "stop" || r1Res.text != "[A-result]" {
		t.Fatalf("t1 result failed: %+v\nlogs:\n%s", r1Res, logs())
	}

	rSum := <-sumCh
	if rSum.finish != "stop" {
		t.Fatalf("summary request failed: %+v\nlogs:\n%s", rSum, logs())
	}

	// Follow-up normal turn still resumes the same session with only the new message.
	u2 := um("MODE:echo <<after-all>>")
	r2 := parseReply(t, e.post("k", body("["+u0+","+a0+","+u1+","+assistantCalls(r1.calls)+","+toolJSON(r1.calls[0].id, "A-result")+","+am("[A-result]")+","+u2+"]", toolsA)))
	if r2.finish != "stop" || r2.text != "after-all" {
		t.Fatalf("t2 failed: %+v", r2)
	}

	out := logs()
	if strings.Contains(out, "replaced by a newer request") || strings.Contains(out, "still busy") {
		t.Fatalf("summary request killed or timed out busy turn:\n%s", out)
	}
	if len(e.in("session/new")) != 1 || len(e.in("session/cancel")) != 0 {
		t.Fatalf("expected 1 session/new and 0 session/cancel; new=%d cancel=%d", len(e.in("session/new")), len(e.in("session/cancel")))
	}
	if !strings.Contains(out, "summary request answered on conv fake-1, not committed\n") {
		t.Fatalf("expected summary log in:\n%s", out)
	}
}

func TestACPToolChoiceNoneStillCommitsConversation(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1")

	u1, a1 := um("MODE:echo <<first>>"), am("first")
	noneBody := `{"stream":true,"tool_choice":"none","messages":[` + u1 + `],"tools":` + toolsA + `}`
	r1 := parseReply(t, e.post("k", noneBody))
	if r1.text != "first" || r1.finish != "stop" {
		t.Fatalf("tool_choice=none turn failed: %+v", r1)
	}

	u2 := um("MODE:echo <<second>>")
	r2 := parseReply(t, e.post("k", body("["+u1+","+a1+","+u2+"]", toolsA)))
	if r2.text != "second" || r2.finish != "stop" {
		t.Fatalf("t2 failed: %+v", r2)
	}

	if len(e.in("session/new")) != 1 {
		t.Fatalf("expected 1 session/new, got %d\nlogs:\n%s", len(e.in("session/new")), logs())
	}
	pts := promptTexts(e)
	if len(pts) != 2 || strings.Contains(pts[1], "first") || !strings.Contains(pts[1], "second") {
		t.Fatalf("expected t2 to resume with only u2: %q", pts)
	}
	if strings.Contains(logs(), "summary request answered") {
		t.Fatalf("tool_choice=none must not log summary request:\n%s", logs())
	}
	mu.Lock()
	convs := append([]conv(nil), sessions["k"]...)
	mu.Unlock()
	if len(convs) != 1 || len(convs[0].hashes) != 3 {
		t.Fatalf("tool_choice=none turn should be committed (expected 3 hashes after t2): %+v", convs)
	}
}

func TestPrintSummaryRequestDoesNotCommitConversation(t *testing.T) {
	logs := captureLog(t)
	stub := useStubAgy(t, "resume-ok")
	mu.Lock()
	sessions, sessionOrder = map[string][]conv{}, nil
	clearSysCache()
	mu.Unlock()
	ts := testServer(t)

	turn := func(msgs, tools string, stream bool) string {
		b := `{"stream":` + stringify(stream) + `,"messages":` + msgs
		if tools != "" {
			b += `,"tools":` + tools
		}
		b += `}`
		_, resp, _ := do(t, ts, "POST", "/v1/chat/completions", b, "X-Opencode-Session-Id", "k")
		return resp
	}

	u1, a1 := um("u1"), am("full replay")
	if got := turn("["+u1+"]", "", false); !strings.Contains(got, `"content":"full replay"`) {
		t.Fatalf("t1 failed: %s", got)
	}
	turn("["+u1+","+a1+","+um(testCompactInitial)+"]", toolsA, true)
	if got := turn("["+u1+","+a1+","+um("u2")+"]", "", false); !strings.Contains(got, `"content":"resumed"`) {
		t.Fatalf("t2 failed (replayed instead of resumed): %s\nstub:\n%s\nlogs:\n%s", got, stub(), logs())
	}

	const latest = "The latest user message replaces any earlier plan, style or format in this conversation. Follow it."
	esc := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(s, "\n", "\\n"), "\"", "\\\"")
	}
	wantStub := "ARGS: --model gemini-4-neon-medium " + agyArgs + "\nCWD: /tmp\nSTDIN: {\"event\":\"user\",\"message\":{\"content\":\"System: " + esc(cavemanText) + "\\n\\nUser: u1\"}}\n" +
		"ARGS: --model gemini-4-neon-medium --conversation conv-new " + agyArgs + "\nCWD: /tmp\nSTDIN: {\"event\":\"user\",\"message\":{\"content\":\"" + latest + "\\n\\nUser: " + esc(testCompactInitial) + "\\n\\nSystem: " + noToolsNote + "\"}}\n" +
		"ARGS: --model gemini-4-neon-medium --conversation conv-new " + agyArgs + "\nCWD: /tmp\nSTDIN: {\"event\":\"user\",\"message\":{\"content\":\"" + latest + "\\n\\nUser: u2\"}}\n"
	if got := stub(); got != wantStub {
		t.Fatalf("stub invocations:\n got %q\nwant %q", got, wantStub)
	}
	out := logs()
	if !strings.Contains(out, "summary request answered on conv conv-new, not committed\n") {
		t.Fatalf("expected summary log in:\n%s", out)
	}
	if strings.Count(out, "resume k conv=conv-new send=1/3\n") != 2 {
		t.Fatalf("expected two resume send=1/3 logs:\n%s", out)
	}
}

func TestACPSummaryLogContainsNoMessageContentAndSkipsBridgeCompact(t *testing.T) {
	const secret = "UNIQUE_SUMMARY_SECRET_918273"
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "AGY_PROXY_COMPACT_AT", "1000")

	u1, a1 := um("MODE:echo <<ok>> USED:500"), am("ok")
	e.post("k", body("["+u1+"]", toolsA))

	sumWithSecret := strings.Replace(testCompactInitial, "## Next Steps", "## Next Steps\n"+secret+"\nUSED:5000", 1)
	// Send without tools as well to verify summaryRequest itself suppresses AGY_PROXY_COMPACT_AT.
	rSum := parseReply(t, e.post("k", body("["+u1+","+a1+","+um(sumWithSecret)+"]", "")))
	if rSum.finish != "stop" {
		t.Fatalf("summary failed: %+v", rSum)
	}
	time.Sleep(100 * time.Millisecond)
	for _, p := range promptTexts(e) {
		if p == "/compact" {
			t.Fatalf("summary request must not trigger bridge /compact: %q", promptTexts(e))
		}
	}
	out := logs()
	if !strings.Contains(out, "summary request answered on conv fake-1, not committed\n") {
		t.Fatalf("expected summary log in:\n%s", out)
	}
	if strings.Contains(out, secret) {
		t.Fatalf("summary log leaked message content:\n%s", out)
	}
}
