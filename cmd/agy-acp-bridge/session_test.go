package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The sequences (commit / find / drop) come from testdata/expected.json, where each find's
// outcome and the final session map were produced by proxy.mjs's own findConv/commitConv.
func TestSessionMatching(t *testing.T) {
	for _, c := range loadExpected(t).Sessions {
		t.Run(c.Name, func(t *testing.T) {
			sessions, sessionOrder = map[string][]conv{}, nil
			var results []string
			for _, o := range mustParse(t, c.Ops).([]any) {
				key, model, id := toStr(get(o, "key")), toStr(get(o, "model")), toStr(get(o, "conv"))
				msgs, _ := get(o, "msgs").([]any)
				switch get(o, "op") {
				case "commit":
					commitConv(key, id, model, msgs, toStr(get(o, "sys")))
				case "drop":
					dropConv(key, id)
				case "find":
					if found, delta := findConv(key, model, msgs); found != nil {
						results = append(results, fmt.Sprintf("%s %d %s", found.id, len(delta), found.sys))
					} else {
						results = append(results, "none")
					}
				}
			}
			if !slices.Equal(results, c.Results) {
				t.Errorf("find results\n got %q\nwant %q", results, c.Results)
			}
			var state []string
			for _, k := range sessionOrder {
				var ids []string
				for _, cv := range sessions[k] {
					ids = append(ids, cv.id)
				}
				state = append(state, k+":"+strings.Join(ids, ","))
			}
			if len(state) != c.Keys || len(sessions) != c.Keys {
				t.Errorf("%d sessions (%d in order list), want %d", len(sessions), len(state), c.Keys)
			}
			first := state[:min(3, len(state))]
			last := state[max(0, len(state)-2):]
			if !slices.Equal(first, c.First) || !slices.Equal(last, c.Last) {
				t.Errorf("session order\n first %q last %q\nwant %q %q", first, last, c.First, c.Last)
			}
		})
	}
}
