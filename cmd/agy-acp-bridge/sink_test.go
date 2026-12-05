package main

import (
	"strings"
	"testing"
)

// Each scenario is a sequence of sink calls; the expected response text comes from running
// the same calls on proxy.mjs's streamSink/jsonSink with a recording response object.
func TestSinkOutput(t *testing.T) {
	for _, c := range loadExpected(t).Sinks {
		t.Run(c.Kind+" "+c.Ops, func(t *testing.T) {
			s := newSink(c.Kind == "stream", "chatcmpl-1", 123, "m1")
			for _, op := range mustParse(t, c.Ops).([]any) {
				a := op.([]any)
				arg := func(i int) any {
					if i >= len(a) || a[i] == nil {
						return nil
					}
					return a[i]
				}
				switch a[0] {
				case "text":
					s.text(a[1])
				case "think":
					s.think(a[1].(string))
				case "tools":
					var calls []queuedCall
					for _, c := range a[1].([]any) {
						calls = append(calls, queuedCall{toStr(get(c, "id")), get(c, "name"), toStr(get(c, "args"))})
					}
					s.tools(calls, arg(2))
				case "end":
					msg, _ := arg(1).(string)
					s.end(msg, arg(2))
				}
			}
			if c.Kind == "stream" {
				if got := strings.Join(s.chunks, ""); got != c.Body {
					t.Errorf("\n got %q\nwant %q", got, c.Body)
				}
				return
			}
			if s.status != c.Code || s.body != c.Body {
				t.Errorf("\n got %d %q\nwant %d %q", s.status, s.body, c.Code, c.Body)
			}
		})
	}
}

func TestUsageMapping(t *testing.T) {
	for _, c := range loadExpected(t).Usages {
		if got := stringify(toUsage(mustParse(t, c.In))); got != c.Want {
			t.Errorf("toUsage(%s)\n got %s\nwant %s", c.In, got, c.Want)
		}
	}
}
