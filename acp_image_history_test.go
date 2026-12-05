package main

import (
	"strings"
	"testing"
)

func imageUser(text, data string) string {
	return `{"role":"user","content":[{"type":"text","text":` + stringify(text) + `},{"type":"image_url","image_url":{"url":"data:image/png;base64,` + data + `"}}]}`
}

func TestACPHistoryImages(t *testing.T) {
	old := imageUser("first", "YQ==")
	current := imageUser("MODE:echo <<ok>>", "Yg==")
	// The older turn has four base64 bytes; the current turn does not count.
	for _, mode := range []string{"", "unknown", "-1", "0", "5", "4"} {
		t.Run("mode="+mode, func(t *testing.T) {
			e := startACP(t, "AGY_PROXY_ACP_HISTORY_IMAGE_THRESHOLD_BYTES", mode)
			messages := "[" + old + "," + am("seen") + "," + current + "," + imageUser("also this", "Yw==") +
				"," + am("done") + "," + um("<system-update>updated</system-update>") + "]"
			e.post("k", body(messages, ""))
			p := stringify(get(e.in("session/prompt")[0], "prompt"))
			if strings.Contains(p, "YQ==") != (mode != "4") ||
				strings.Contains(p, "[Earlier user image omitted]") != (mode == "4") ||
				!strings.Contains(p, "Yg==") || !strings.Contains(p, "Yw==") || !strings.Contains(p, "User: first") {
				t.Fatalf("blocks: %s", p)
			}
		})
	}
}

func TestACPImageHistoryResumeKeepsAllDeltaImages(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_HISTORY_IMAGE_THRESHOLD_BYTES", "1")
	first := imageUser("MODE:echo <<one>>", "YQ==")
	e.post("k", body("["+first+"]", ""))
	delta := imageUser("two", "Yg==") + "," + am("three") + "," + imageUser("MODE:echo <<four>>", "Yw==")
	e.post("k", body("["+first+","+am("one")+","+delta+"]", ""))
	p := stringify(get(e.in("session/prompt")[1], "prompt"))
	if len(e.in("session/new")) != 1 || strings.Contains(p, "YQ==") ||
		!strings.Contains(p, "Yg==") || !strings.Contains(p, "Yw==") {
		t.Fatalf("expected only delta images: %s", p)
	}
}

func TestACPImageHistoryFailedReopen(t *testing.T) {
	e := startACP(t, "AGY_PROXY_ACP_HISTORY_IMAGE_THRESHOLD_BYTES", "1", "FAKE_RESUME_FAIL", "all")
	first := imageUser("first", "YQ==")
	prefix := "[" + first + "," + am("seen") + ","
	e.post("k", body("["+first+"]", ""))
	e.post("k", body(prefix+um("MODE:die")+"]", ""))
	e.post("k", body(prefix+imageUser("two", "Yg==")+","+am("three")+","+imageUser("four", "Yw==")+"]", ""))
	prompts := e.in("session/prompt")
	p := stringify(get(prompts[len(prompts)-1], "prompt"))
	if len(e.in("session/load")) != 1 || len(e.in("session/new")) != 2 ||
		!strings.Contains(p, "[Earlier user image omitted]") || strings.Contains(p, "YQ==") ||
		!strings.Contains(p, "Yg==") || !strings.Contains(p, "Yw==") {
		t.Fatalf("re-prime: %s", p)
	}
}
