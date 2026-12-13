package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func postModel(e *acpEnv, key, model, msgs, tools string) string {
	e.t.Helper()
	b := `{"stream":true,"model":` + stringify(model) + `,"messages":` + msgs
	if tools != "" {
		b += `,"tools":` + tools
	}
	b += `}`
	return e.post(key, b)
}

func waitCompactPrompts(t *testing.T, e *acpEnv, want int) {
	t.Helper()
	for i := 0; i < 300; i++ {
		n := 0
		for _, p := range promptTexts(e) {
			if p == "/compact" {
				n++
			}
		}
		if n >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d /compact prompt(s); got prompts: %q", want, promptTexts(e))
}

func waitLogSub(t *testing.T, logs func() string, sub string) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if strings.Contains(logs(), sub) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in logs:\n%s", sub, logs())
}

// a) Disabled by default: a turn with large context does not send /compact.
func TestACPCompactDisabledByDefault(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t)
	r := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+um("MODE:echo <<hi>> USED:600000")+"]", ""))
	if r.text != "hi" || r.finish != "stop" {
		t.Fatalf("unexpected reply: %+v", r)
	}
	time.Sleep(100 * time.Millisecond)
	if pts := promptTexts(e); len(pts) != 1 {
		t.Fatalf("expected 1 prompt, got %d: %q", len(pts), pts)
	}
	if strings.Contains(logs(), "compacting") || strings.Contains(logs(), "compacted") {
		t.Fatalf("unexpected compaction log: %s", logs())
	}
}

func TestACPTemporarySessionsSkipBackgroundCompaction(t *testing.T) {
	for _, kind := range []string{"title", "generate"} {
		t.Run(kind, func(t *testing.T) {
			e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")
			body := `{"model":"gemini-4-neon-medium","stream":true,"messages":[` + um("MODE:echo <<ok>> USED:1200") + `]}`
			r := parseReply(t, postH(e, "k", body, "X-Agy-Request-Kind", kind))
			if r.text != "ok" {
				t.Fatalf("unexpected %s response", kind)
			}
			e.waitLog(`"method":"session/close"`)
			if n := len(e.in("session/prompt")); n != 1 {
				t.Fatalf("temporary %s ran %d prompts; want one", kind, n)
			}
		})
	}
}

// b) Enabled & used >= threshold: sends /compact on same sessionId, logs compacting & compacted,
// and client receives normal HTTP response with nothing extra.
func TestACPCompactTriggeredAtThreshold(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")
	r := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+um("MODE:echo <<hello>> USED:1200")+"]", ""))
	if r.text != "hello" || r.finish != "stop" || r.think != "" || len(r.calls) != 0 {
		t.Fatalf("unexpected HTTP reply: %+v", r)
	}
	waitCompactPrompts(t, e, 1)
	waitLogSub(t, logs, "acp fake-1 compacted ")

	prompts := e.in("session/prompt")
	if len(prompts) != 2 {
		t.Fatalf("expected 2 prompts, got %d", len(prompts))
	}
	if get(prompts[1], "sessionId") != "fake-1" {
		t.Errorf("wrong sessionId for /compact: %v", prompts[1])
	}
	blks, _ := get(prompts[1], "prompt").([]any)
	if len(blks) != 1 || toStr(get(blks[0], "type")) != "text" || toStr(get(blks[0], "text")) != "/compact" {
		t.Errorf("expected single text block /compact, got %v", blks)
	}
	out := logs()
	if !strings.Contains(out, "acp fake-1 compacting ctx=1200 threshold=1000\n") {
		t.Errorf("missing compacting log in:\n%s", out)
	}
	if !strings.Contains(out, "acp fake-1 compacted in=80 cached=30 out=0 ms=") {
		t.Errorf("missing compacted log in:\n%s", out)
	}
	mu.Lock()
	convs := sessions["k"]
	mu.Unlock()
	if len(convs) != 1 || convs[0].id != "fake-1" || len(convs[0].hashes) != 1 {
		t.Errorf("sessions[k] altered unexpectedly by /compact: %+v", convs)
	}
}

// Threshold formats: 250K, 0.25M, 250000, and 0 / invalid.
func TestACPCompactThresholdFormatsAndStartupLog(t *testing.T) {
	for _, tc := range []struct {
		val         string
		used        int
		wantCompact bool
	}{
		{"250K", 249999, false},
		{"250K", 250000, true},
		{"0.25M", 249999, false},
		{"0.25M", 250000, true},
		{"250000", 250000, true},
		{"0", 500000, false},
		{"bogus", 500000, false},
		{"-100", 500000, false},
		{"12.5", 500000, false},
	} {
		t.Run(tc.val+"_"+strconv.Itoa(tc.used), func(t *testing.T) {
			logs := captureLog(t)
			e := startACP(t, "AGY_PROXY_COMPACT_AT", tc.val)
			r := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+um("MODE:echo <<ok>> USED:"+strconv.Itoa(tc.used))+"]", ""))
			if r.text != "ok" {
				t.Fatalf("reply: %+v", r)
			}
			if tc.wantCompact {
				waitCompactPrompts(t, e, 1)
				waitLogSub(t, logs, "compacted ")
			} else {
				time.Sleep(100 * time.Millisecond)
				if n := len(e.in("session/prompt")); n != 1 {
					t.Fatalf("expected no /compact for %q used=%d, got %d prompts", tc.val, tc.used, n)
				}
			}
		})
	}

	t.Run("invalid value logs one line at startup", func(t *testing.T) {
		dir := t.TempDir()
		f, _ := os.CreateTemp(dir, "out")
		cmd := exec.Command(os.Args[0])
		cmd.Stdout, cmd.Stderr = f, f
		cmd.Env = append(os.Environ(),
			"FAKE_PROXY_MAIN=1",
			"AGY_PROXY_BACKEND=acp",
			"AGY_PROXY_HOST=127.0.0.1",
			"AGY_PROXY_PORT=0",
			"AGY_PROXY_TOKEN=tok",
			"AGY_PROXY_COMPACT_AT=not-a-number",
			"AGY_PROXY_ACP_CWD="+filepath.Join(dir, "cwd"),
		)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			cmd.Process.Kill()
			cmd.Wait()
		}()
		var out string
		for i := 0; i < 100; i++ {
			b, _ := os.ReadFile(f.Name())
			out = string(b)
			if strings.Contains(out, "listening on") {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !strings.Contains(out, "AGY_PROXY_COMPACT_AT") {
			t.Fatalf("expected startup log warning for invalid AGY_PROXY_COMPACT_AT, got:\n%s", out)
		}
	})
}

// c) Below threshold: no /compact.
func TestACPCompactBelowThreshold(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")
	r := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+um("MODE:echo <<ok>> USED:999")+"]", ""))
	if r.text != "ok" {
		t.Fatalf("reply: %+v", r)
	}
	time.Sleep(100 * time.Millisecond)
	if len(e.in("session/prompt")) != 1 || strings.Contains(logs(), "compacting") {
		t.Fatalf("expected no compaction below threshold; prompts=%q logs=%s", promptTexts(e), logs())
	}
}

// d) Non-Gemini model: no /compact even when used >= threshold.
func TestACPCompactSkipsNonGeminiModel(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")
	r := parseReply(t, postModel(e, "k", "claude-opus-5-5-medium", "["+um("MODE:echo <<ok>> USED:5000")+"]", ""))
	if r.text != "ok" {
		t.Fatalf("reply: %+v", r)
	}
	time.Sleep(100 * time.Millisecond)
	if len(e.in("session/prompt")) != 1 || strings.Contains(logs(), "compacting") {
		t.Fatalf("expected no compaction for non-gemini model; prompts=%q logs=%s", promptTexts(e), logs())
	}
}

// e) A request arriving while compaction is slow waits (never kills or times out at 15s),
// and its prompt reaches fake agy AFTER /compact. Also verifies the first HTTP response returns
// immediately without waiting for compaction, and refreshTools during compaction also waits.
func TestACPCompactNewRequestWaitsWithoutKilling(t *testing.T) {
	t.Run("normal resume waits past 15s cap", func(t *testing.T) {
		savedBusy := acpBusyTimeout
		acpBusyTimeout = 150 * time.Millisecond
		t.Cleanup(func() { acpBusyTimeout = savedBusy })

		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000", "FAKE_COMPACT_DELAY_MS", "600")
		u1 := um("MODE:echo <<first>> USED:2000")
		start := time.Now()
		r1 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		if r1.text != "first" {
			t.Fatalf("first reply: %+v", r1)
		}
		if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
			t.Fatalf("first HTTP response waited %v for background compaction", elapsed)
		}
		e.waitLog("EV compact fake-1")

		u2 := um("MODE:echo <<second>> USED:500")
		r2 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("first")+","+u2+"]", ""))
		if r2.text != "second" || r2.finish != "stop" {
			t.Fatalf("second reply: %+v\nlogs:\n%s", r2, logs())
		}
		pts := promptTexts(e)
		if len(pts) != 3 {
			t.Fatalf("expected 3 prompts (turn1, /compact, turn2), got %d: %q", len(pts), pts)
		}
		if pts[1] != "/compact" || !strings.Contains(pts[2], "second") {
			t.Errorf("wrong order of prompts: %q", pts)
		}
		if len(e.in("session/cancel")) != 0 || len(e.in("session/new")) != 1 {
			t.Errorf("compaction must not be cancelled or start a new session; cancels=%d new=%d", len(e.in("session/cancel")), len(e.in("session/new")))
		}
		if strings.Contains(logs(), "replaced by a newer request") || strings.Contains(logs(), "still busy") {
			t.Errorf("unexpected kill/busy error in logs:\n%s", logs())
		}
	})

	t.Run("refreshTools request waits during compaction", func(t *testing.T) {
		savedBusy := acpBusyTimeout
		acpBusyTimeout = 150 * time.Millisecond
		t.Cleanup(func() { acpBusyTimeout = savedBusy })

		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "AGY_PROXY_COMPACT_AT", "1000", "FAKE_COMPACT_DELAY_MS", "600")
		u1 := um("MODE:echo <<first>> USED:2000")
		r1 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", toolsA))
		if r1.text != "first" {
			t.Fatalf("first reply: %+v", r1)
		}
		e.waitLog("EV compact fake-1")

		changed := strings.Replace(toolsA, `"number"`, `"string"`, 1)
		u2 := um("MODE:echo <<second>> USED:500")
		r2 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("first")+","+u2+"]", changed))
		if r2.text != "second" || r2.finish != "stop" {
			t.Fatalf("second reply: %+v\nlogs:\n%s", r2, logs())
		}
		if len(e.in("session/cancel")) != 0 || len(e.in("session/resume")) != 1 {
			t.Errorf("expected no cancel and 1 resume after compaction; cancels=%d resume=%d", len(e.in("session/cancel")), len(e.in("session/resume")))
		}
		pts := promptTexts(e)
		if len(pts) != 3 || pts[1] != "/compact" || !strings.Contains(pts[2], "second") {
			t.Errorf("wrong order of prompts: %q", pts)
		}
	})
}

// f) If /compact fails or times out, logs "compaction failed" and the next turn works normally.
func TestACPCompactFailureLogsAndReleasesSession(t *testing.T) {
	t.Run("rpc error", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000", "FAKE_COMPACT_FAIL", "1")
		u1 := um("MODE:echo <<first>> USED:1500")
		r1 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		if r1.text != "first" {
			t.Fatalf("first reply: %+v", r1)
		}
		waitLogSub(t, logs, "acp fake-1 compaction failed")
		if strings.Contains(logs(), "fake compact error") {
			t.Fatal("compaction logged the upstream RPC diagnostic")
		}

		u2 := um("MODE:echo <<second>> USED:500")
		r2 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("first")+","+u2+"]", ""))
		if r2.text != "second" || r2.finish != "stop" {
			t.Fatalf("second reply after failed compaction: %+v", r2)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		savedCompact := acpCompactTimeout
		acpCompactTimeout = 120 * time.Millisecond
		t.Cleanup(func() { acpCompactTimeout = savedCompact })

		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000", "FAKE_COMPACT_DELAY_MS", "2000")
		u1 := um("MODE:echo <<first>> USED:1500")
		r1 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		if r1.text != "first" {
			t.Fatalf("first reply: %+v", r1)
		}
		waitLogSub(t, logs, "acp fake-1 compaction failed: timed out after")

		u2 := um("MODE:echo <<second>> USED:500")
		r2 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("first")+","+u2+"]", ""))
		if r2.text != "second" || r2.finish != "stop" {
			t.Fatalf("second reply after compaction timeout: %+v", r2)
		}
	})
}

// g) No compaction log line contains prompt or message text.
func TestACPCompactLogsContainNoMessageContent(t *testing.T) {
	const secret = "UNIQUE_SECRET_MARKER_987654"
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")
	r := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+um("MODE:echo <<"+secret+">> USED:1500")+"]", ""))
	if r.text != secret {
		t.Fatalf("reply: %+v", r)
	}
	waitCompactPrompts(t, e, 1)
	waitLogSub(t, logs, "acp fake-1 compacted ")
	if strings.Contains(logs(), secret) {
		t.Fatalf("logs leaked message content:\n%s", logs())
	}
}

// Trigger conditions: max_tokens triggers compaction; OpenCode's noTools compaction request does not.
func TestACPCompactMaxTokensAndNoTools(t *testing.T) {
	t.Run("max_tokens triggers", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")
		r := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+um("MODE:tokenlimit USED:1500")+"]", ""))
		if r.finish != "length" {
			t.Fatalf("expected length finish_reason, got %+v", r)
		}
		waitCompactPrompts(t, e, 1)
		waitLogSub(t, logs, "acp fake-1 compacted ")
	})

	t.Run("noTools request does not trigger", func(t *testing.T) {
		_ = captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")
		history := um("MODE:echo <<ok>> USED:5000") + "," + am("did things") + "," + um(testCompactInitial)
		r := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+history+"]", toolsA))
		if r.finish != "stop" {
			t.Fatalf("reply: %+v", r)
		}
		time.Sleep(100 * time.Millisecond)
		for _, p := range promptTexts(e) {
			if p == "/compact" {
				t.Fatalf("noTools compaction request must not trigger /compact: %q", promptTexts(e))
			}
		}
	})
}

// After compaction, asess.lastUsed is 0: the usage_update agy sends during /compact counts
// the compaction call itself (about the old context), not what is left afterwards.
func TestACPCompactResetsLastUsed(t *testing.T) {
	t.Run("without usage_update sets lastUsed to 0", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")
		u1 := um("MODE:echo <<one>> USED:2000")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		waitLogSub(t, logs, "acp fake-1 compacted ")

		u2 := um("MODE:echo <<two>> USED:500")
		r2 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("one")+","+u2+"]", ""))
		cached := num0(get(get(r2.usage, "prompt_tokens_details"), "cached_tokens"))
		if cached != 0 {
			t.Errorf("expected cached_tokens=0 after compaction without usage_update, got %v (usage=%v)", cached, r2.usage)
		}
	})

	t.Run("usage_update during compaction is ignored", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000", "FAKE_COMPACT_USED", "200")
		u1 := um("MODE:echo <<one>> USED:2000")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		waitLogSub(t, logs, "acp fake-1 compacted ")

		u2 := um("MODE:echo <<two>> USED:500")
		r2 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("one")+","+u2+"]", ""))
		cached := num0(get(get(r2.usage, "prompt_tokens_details"), "cached_tokens"))
		if cached != 0 {
			t.Errorf("expected cached_tokens=0 despite the usage_update sent during /compact, got %v (usage=%v)", cached, r2.usage)
		}
	})
}

// Verify compaction holds c.leases so acpLease does not replace the child process mid-compaction.
func TestACPCompactHoldsLeaseAgainstChildReplacement(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000", "FAKE_COMPACT_DELAY_MS", "500")
	acpSlots = 1

	r1 := parseReply(t, postModel(e, "k1", "gemini-4-neon-medium", "["+um("MODE:echo <<one>> USED:2000")+"]", toolsA))
	if r1.text != "one" {
		t.Fatalf("r1: %+v", r1)
	}
	e.waitLog("EV compact fake-1")

	// k2 needs a new slot while acpSlots==1, so it must wait until k1's compaction finishes
	// and releases c.leases before replacing the child process.
	r2 := parseReply(t, postModel(e, "k2", "gemini-4-neon-medium", "["+um("MODE:echo <<two>> USED:500")+"]", toolsA))
	if r2.text != "two" {
		t.Fatalf("r2: %+v", r2)
	}
	out := logs()
	compactIdx := strings.Index(out, "acp fake-1 compacted ")
	replacedIdx := strings.Index(out, " replaced\n")
	if compactIdx < 0 || replacedIdx < 0 || compactIdx > replacedIdx {
		t.Fatalf("child replaced before compaction finished:\n%s", out)
	}
}

func TestACPCompactCooldownAndPostCompact(t *testing.T) {
	// a) Compaction does not reduce context: next turn logs "after compaction ctx=" and
	// does NOT trigger another /compact until ctxUsed >= postCompact + threshold/2.
	t.Run("non-reducing compaction waits for postCompact + threshold/2", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")

		u1 := um("MODE:echo <<t1>> USED:1200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		waitCompactPrompts(t, e, 1)
		waitLogSub(t, logs, "acp fake-1 compacted ")

		// Turn 2: context stayed above threshold (1100 >= 1000), but must NOT re-compact
		// since 1100 < 1100 + 500 = 1600.
		u2 := um("MODE:echo <<t2>> USED:1100")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+"]", ""))
		waitLogSub(t, logs, "acp fake-1 after compaction ctx=1100\n")

		// Turn 3: still above threshold (1599) but < 1100 + 500 = 1600 -> no /compact.
		u3 := um("MODE:echo <<t3>> USED:1599")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+","+am("t2")+","+u3+"]", ""))
		time.Sleep(100 * time.Millisecond)
		if got := countCompactPrompts(e); got != 1 {
			t.Fatalf("expected still 1 /compact before 1600, got %d; prompts=%q", got, promptTexts(e))
		}

		// Turn 4: reaches postCompact + threshold/2 (1600) -> triggers second /compact.
		u4 := um("MODE:echo <<t4>> USED:1600")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+","+am("t2")+","+u3+","+am("t3")+","+u4+"]", ""))
		waitCompactPrompts(t, e, 2)
		waitLogSub(t, logs, "acp fake-1 compacting ctx=1600 threshold=1000\n")
	})

	// b) Compaction reduces context: turns below threshold do not compact,
	// and a later turn back at >= threshold (and >= postCompact + threshold/2) does.
	t.Run("reducing compaction allows next compaction at threshold", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")

		u1 := um("MODE:echo <<t1>> USED:1200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		waitCompactPrompts(t, e, 1)
		waitLogSub(t, logs, "acp fake-1 compacted ")

		// Turn 2: reduced to 200 (< 1000). Records postCompact=200.
		u2 := um("MODE:echo <<t2>> USED:200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+"]", ""))
		waitLogSub(t, logs, "acp fake-1 after compaction ctx=200\n")

		// Turn 3: grows to 900 (< 1000) -> no /compact.
		u3 := um("MODE:echo <<t3>> USED:900")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+","+am("t2")+","+u3+"]", ""))
		time.Sleep(100 * time.Millisecond)
		if got := countCompactPrompts(e); got != 1 {
			t.Fatalf("expected 1 /compact below threshold, got %d", got)
		}

		// Turn 4: reaches 1000 (>= 1000 and >= 200 + 500) -> compacts again.
		u4 := um("MODE:echo <<t4>> USED:1000")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+","+am("t2")+","+u3+","+am("t3")+","+u4+"]", ""))
		waitCompactPrompts(t, e, 2)
		waitLogSub(t, logs, "acp fake-1 compacting ctx=1000 threshold=1000\n")
	})

	// c) after compaction log line contains no message content.
	t.Run("after compaction log contains no message text", func(t *testing.T) {
		const secret = "AFTER_COMPACT_SECRET_XYZ_42"
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")

		u1 := um("MODE:echo <<first>> USED:1200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		waitCompactPrompts(t, e, 1)
		waitLogSub(t, logs, "acp fake-1 compacted ")

		u2 := um("MODE:echo <<" + secret + ">> USED:400")
		r2 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("first")+","+u2+"]", ""))
		if r2.text != secret {
			t.Fatalf("unexpected reply: %+v", r2)
		}
		waitLogSub(t, logs, "acp fake-1 after compaction ctx=400\n")
		if strings.Contains(logs(), secret) {
			t.Fatalf("logs leaked message content:\n%s", logs())
		}
	})

	// Failed or zero-context turn after compaction keeps pending measurement for the next good turn.
	t.Run("failed or zero-ctx turn stays pending", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")

		u1 := um("MODE:echo <<t1>> USED:1200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		waitCompactPrompts(t, e, 1)
		waitLogSub(t, logs, "acp fake-1 compacted ")

		// Turn 2 fails (API error) -> must not log after compaction or clear pending.
		u2 := um("MODE:apionce USED:1100")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+"]", ""))
		if strings.Contains(logs(), "after compaction") {
			t.Fatalf("failed turn must not record after compaction:\n%s", logs())
		}

		// Turn 3 reports NOUSAGE (ctxUsed=0) -> must not record after compaction or clear pending.
		u3 := um("MODE:echo <<ok3>> NOUSAGE")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u3+"]", ""))
		if strings.Contains(logs(), "after compaction") {
			t.Fatalf("zero-ctx turn must not record after compaction:\n%s", logs())
		}

		// Turn 4 succeeds with USED:1150 -> now records after compaction ctx=1150 and skips re-compacting.
		u4 := um("MODE:echo <<ok4>> USED:1150")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u3+","+am("ok3")+","+u4+"]", ""))
		waitLogSub(t, logs, "acp fake-1 after compaction ctx=1150\n")
		time.Sleep(100 * time.Millisecond)
		if got := countCompactPrompts(e); got != 1 {
			t.Fatalf("expected 1 /compact after deferred measurement, got %d", got)
		}
	})

	// Reopened session starts without postCompact.
	t.Run("reopened session clears postCompact", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "AGY_PROXY_COMPACT_AT", "1000")

		u1 := um("MODE:echo <<t1>> USED:1200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", toolsA))
		waitCompactPrompts(t, e, 1)
		waitLogSub(t, logs, "acp fake-1 compacted ")

		// Turn 2 sets postCompact=1100 (cooldown up to 1600).
		u2 := um("MODE:echo <<t2>> USED:1100")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+"]", toolsA))
		waitLogSub(t, logs, "acp fake-1 after compaction ctx=1100\n")

		// Turn 3 changes tools -> refreshTools reopens the session with session/resume,
		// clearing postCompact so USED:1200 triggers compaction again without waiting for 1600.
		changed := strings.Replace(toolsA, `"number"`, `"string"`, 1)
		u3 := um("MODE:echo <<t3>> USED:1200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+","+am("t2")+","+u3+"]", changed))
		if len(e.in("session/resume")) != 1 {
			t.Fatalf("expected session/resume on tools refresh, got %d", len(e.in("session/resume")))
		}
		waitCompactPrompts(t, e, 2)
		waitLogSub(t, logs, "acp fake-1 compacting ctx=1200 threshold=1000\n")
	})
}

func countCompactPrompts(e *acpEnv) int {
	n := 0
	for _, p := range promptTexts(e) {
		if p == "/compact" {
			n++
		}
	}
	return n
}

func waitFakeEvent(t *testing.T, e *acpEnv, sub string) {
	t.Helper()
	for i := 0; i < 300; i++ {
		for _, l := range e.lines() {
			if strings.Contains(l, sub) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for fake event %q in:\n%s", sub, strings.Join(e.lines(), "\n"))
}

func TestACPCompactGate(t *testing.T) {
	const unavailLine = "acp fake-1 compaction unavailable: agy does not offer /compact for this agent\n"

	// (a) Without "compact" offered, reaching threshold sends no /compact and logs unavailable once across turns.
	t.Run("without compact offered logs once and sends no compact", func(t *testing.T) {
		const secret = "NO_COMPACT_SECRET_77"
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000", "FAKE_OMIT_COMPACT", "1")

		u1 := um("MODE:echo <<" + secret + ">> USED:1200")
		r1 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		if r1.text != secret {
			t.Fatalf("t1 reply: %+v", r1)
		}
		waitLogSub(t, logs, unavailLine)

		u2 := um("MODE:echo <<t2>> USED:1500")
		r2 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am(secret)+","+u2+"]", ""))
		if r2.text != "t2" {
			t.Fatalf("t2 reply: %+v", r2)
		}

		u3 := um("MODE:echo <<t3>> USED:2000")
		r3 := parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am(secret)+","+u2+","+am("t2")+","+u3+"]", ""))
		if r3.text != "t3" {
			t.Fatalf("t3 reply: %+v", r3)
		}

		time.Sleep(100 * time.Millisecond)
		if got := countCompactPrompts(e); got != 0 {
			t.Fatalf("expected 0 /compact prompts, got %d: %q", got, promptTexts(e))
		}
		out := logs()
		if got := strings.Count(out, unavailLine); got != 1 {
			t.Fatalf("expected unavailable log once, got %d:\n%s", got, out)
		}
		if strings.Contains(out, secret) {
			t.Fatalf("logs leaked message content:\n%s", out)
		}
	})

	// Session that never received available_commands_update counts as not offered.
	t.Run("no available_commands_update counts as not offered", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000", "FAKE_NO_COMMANDS_UPDATE", "1")

		u1 := um("MODE:echo <<t1>> USED:1200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		waitLogSub(t, logs, unavailLine)

		time.Sleep(100 * time.Millisecond)
		if got := countCompactPrompts(e); got != 0 {
			t.Fatalf("expected 0 /compact prompts, got %d: %q", got, promptTexts(e))
		}
	})

	// (b) An update received while no turn is running is honored.
	t.Run("update between turns is honored", func(t *testing.T) {
		logs := captureLog(t)
		cmdq := filepath.Join(t.TempDir(), "cmdq")
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000", "FAKE_OMIT_COMPACT", "1", "FAKE_CMD_QUEUE", cmdq)

		u1 := um("MODE:echo <<t1>> USED:1200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		waitLogSub(t, logs, unavailLine)
		if got := countCompactPrompts(e); got != 0 {
			t.Fatalf("expected 0 /compact before update, got %d", got)
		}

		// No turn is running now; send available_commands_update offering "compact".
		if err := os.WriteFile(cmdq, []byte("fake-1:plan,compact\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		waitFakeEvent(t, e, "EV cmd_update fake-1 plan,compact")
		time.Sleep(50 * time.Millisecond)

		u2 := um("MODE:echo <<t2>> USED:1200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+"]", ""))
		waitCompactPrompts(t, e, 1)
		waitLogSub(t, logs, "acp fake-1 compacted ")
	})

	// (c) A later update that removes "compact" stops compaction.
	t.Run("later update removing compact stops compaction", func(t *testing.T) {
		logs := captureLog(t)
		e := startACP(t, "AGY_PROXY_COMPACT_AT", "1000")

		u1 := um("MODE:echo <<t1>> USED:1200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+"]", ""))
		waitCompactPrompts(t, e, 1)
		waitLogSub(t, logs, "acp fake-1 compacted ")

		// Turn 2 measures postCompact=200.
		u2 := um("MODE:echo <<t2>> USED:200")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+"]", ""))
		waitLogSub(t, logs, "acp fake-1 after compaction ctx=200\n")

		// Turn 3 removes "compact" mid-turn while exceeding threshold and cooldown.
		u3 := um("MODE:echo <<t3>> USED:1200 CMDS:plan")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+","+am("t2")+","+u3+"]", ""))
		waitLogSub(t, logs, unavailLine)

		// Turn 4 still has no "compact" offered: stays stopped and does not repeat unavailable log.
		u4 := um("MODE:echo <<t4>> USED:1500")
		parseReply(t, postModel(e, "k", "gemini-4-neon-medium", "["+u1+","+am("t1")+","+u2+","+am("t2")+","+u3+","+am("t3")+","+u4+"]", ""))

		time.Sleep(100 * time.Millisecond)
		if got := countCompactPrompts(e); got != 1 {
			t.Fatalf("expected still 1 /compact after removal, got %d: %q", got, promptTexts(e))
		}
		if got := strings.Count(logs(), unavailLine); got != 1 {
			t.Fatalf("expected unavailable log once, got %d:\n%s", got, logs())
		}
	})
}
