package main

import (
	"strings"
	"testing"
)

func TestACPStopReasonHTTP(t *testing.T) {
	for _, stream := range []bool{true, false} {
		for _, tc := range []struct{ mode, reason string }{{"echo", "stop"}, {"tokenlimit", "length"}} {
			t.Run(tc.mode+stringify(stream), func(t *testing.T) {
				e := startACP(t)
				req := body("["+um("MODE:"+tc.mode+" <<partial output>>")+"]", "")
				if !stream {
					req = strings.Replace(req, `"stream":true`, `"stream":false`, 1)
				}
				raw := e.post("", req)
				var reason, text string
				if stream {
					r := parseReply(t, raw)
					reason, text = r.finish, r.text
				} else {
					choice := get(mustParse(t, raw), "choices").([]any)[0]
					reason = toStr(get(choice, "finish_reason"))
					text = toStr(get(get(choice, "message"), "content"))
				}
				if reason != tc.reason || text != "partial output" {
					t.Fatalf("reason=%q text=%q", reason, text)
				}
			})
		}
	}
}
