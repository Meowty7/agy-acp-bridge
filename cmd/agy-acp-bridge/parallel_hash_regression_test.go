package main

import (
	"strings"
	"testing"
)

func TestACPParallelCallIDsControlReuse(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second string
		wantSessions  int
	}{
		{"same association", "id-a", "id-b", 1},
		{"swapped association", "id-b", "id-a", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := startACP(t)
			msgs := func(first, second string) string {
				return um("look up 1 and 2") + "," +
					assistantCalls([]queuedCall{{first, "alpha", `{"x":1}`}, {second, "alpha", `{"x":2}`}}) + "," +
					toolJSON("id-a", "red") + "," + toolJSON("id-b", "blue") + "," +
					um("MODE:echo <<first>>")
			}
			e.post("same-key", body("["+msgs("id-a", "id-b")+"]", toolsA))
			e.post("same-key", body("["+msgs(tc.first, tc.second)+","+am("first")+","+um("MODE:echo <<second>>")+"]", toolsA))
			if got := len(e.in("session/new")); got != tc.wantSessions {
				t.Fatalf("sessions = %d, want %d", got, tc.wantSessions)
			}
			prompts := promptTexts(e)
			if tc.wantSessions == 2 && (len(prompts) != 2 ||
				!strings.Contains(prompts[1], `alpha with {"x":1} [call id: id-b]`) ||
				!strings.Contains(prompts[1], `alpha with {"x":2} [call id: id-a]`)) {
				t.Fatalf("corrected history missing from prompts: %q", prompts)
			}
		})
	}
}
