package main

import (
	"strings"
	"testing"
)

// A turn stopped by an immediate 401/403 or a terminal 429 must still report the
// usage of the prompt it cancelled, exactly once.
func TestACPCancelledTurnLogsFinalPromptUsage(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  string
	}{
		{"401", um("MODE:apiauth")},
		{"403", um("MODE:apiforbidden")},
		{"429", um("MODE:apierr")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLog(t)
			e := startACP(t, "FAKE_PROMPT_USAGE", "1")
			raw := postH(e, "k", body("["+tc.msg+"]", ""),
				"X-Agy-Request-Kind", "primary", "X-Agy-Structured-Errors", "1")
			if r := parseReply(t, raw); r.finish != "" {
				t.Fatalf("cancelled turn finished successfully: %+v", r)
			}
			waitLogSub(t, logs, "turn kind=primary")
			out := logs()
			if n := strings.Count(out, "turn kind=primary"); n != 1 {
				t.Fatalf("metrics lines %d:\n%s", n, out)
			}
			if !strings.Contains(out, "in=100 cached=50 out=10") {
				t.Fatalf("metrics dropped the final prompt usage:\n%s", out)
			}
		})
	}
}
