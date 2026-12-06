package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func isolatedResults(t *testing.T) {
	t.Helper()
	prev, cap, sweep := resultDir, resultCap, nextResultSweep
	resultDir, resultCap, nextResultSweep = filepath.Join(t.TempDir(), "spills"), 768, time.Time{}
	t.Cleanup(func() { resultDir, resultCap, nextResultSweep = prev, cap, sweep })
}

func TestACPResultCapThroughRelay(t *testing.T) {
	t.Run("direct", func(t *testing.T) { checkResultRelay(t, false) })
	t.Run("wait_result", func(t *testing.T) { checkResultRelay(t, true) })
}

func checkResultRelay(t *testing.T, held bool) {
	isolatedResults(t)
	e := startACP(t)
	if held {
		holdFor(t, 250*time.Millisecond)
	}
	msgs := um(`MODE:tool <<read|{"path":"/file"}>>`)
	r := parseReply(t, e.post("k", body("["+msgs+"]", toolsRead)))
	if len(r.calls) != 1 {
		t.Fatalf("missing call: %+v", r)
	}
	if held {
		e.waitLog("EV waiting for " + r.calls[0].id)
	}
	full := "START\n" + strings.Repeat("🦊", 4000) + "\nEND"
	history := "[" + msgs + "," + assistantCalls(r.calls) + "," + toolJSON(r.calls[0].id, full)
	r = parseReply(t, e.post("k", body(history+"]", toolsRead)))
	preview := strings.TrimSuffix(strings.TrimPrefix(r.text, "["), "]")
	if !utf8.ValidString(preview) || len(preview) > resultCap || !strings.HasPrefix(preview, "START") || !strings.HasSuffix(preview, "END") || !strings.Contains(preview, "Full output saved: ") {
		t.Fatalf("unexpected folded result (%d bytes): %.100s", len(preview), preview)
	}
	files, _ := os.ReadDir(resultDir)
	if len(files) != 1 {
		t.Fatalf("files: %v", files)
	}
	path := filepath.Join(resultDir, files[0].Name())
	if b, err := os.ReadFile(path); err != nil || string(b) != full || !strings.Contains(preview, path) {
		t.Fatal("could not recover original")
	}
	info, _ := files[0].Info()
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	history += "," + am(r.text) + "," + um("MODE:tool <<read|"+stringify(obj{{"path", path}, {"limit", 1}})+">>") + "]"
	page := parseReply(t, e.post("k", body(history, toolsRead)))
	if len(page.calls) != 0 || !strings.Contains(page.text, "1: START\n[continue at offset 2]") {
		t.Fatalf("saved output not read through relay: %+v", page)
	}
}

func TestCachedResultPagingAndIsolation(t *testing.T) {
	isolatedResults(t)
	original := "a\n" + strings.Repeat("中🦊", 800) + "\nz"
	if _, err := saveAndFold(original, "owner", resultCap); err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(resultDir)
	p := filepath.Join(resultDir, files[0].Name())
	tc := obj{{"kind", "read"}, {"rawInput", obj{{"AbsolutePath", "file://" + p}}}}
	if !ownRead(&asess{id: "owner"}, tc) || ownRead(&asess{id: "other"}, tc) {
		t.Fatal("wrong permission")
	}
	args := obj{{"path", p}, {"limit", 1.0}}
	if !isResultRead(args) || !strings.Contains(cachedResultRead(args, "other"), "No saved") {
		t.Fatal("cross-session read")
	}
	var joined strings.Builder
	for i := 1; i <= 200; i++ {
		reply := cachedResultRead(args.set("offset", float64(i)), "owner")
		if !utf8.ValidString(reply) || len(reply) > resultCap || !strings.HasPrefix(reply, strconv.Itoa(i)+": ") {
			t.Fatal(reply)
		}
		line, rest, _ := strings.Cut(reply, "\n")
		joined.WriteString(strings.SplitN(line, ": ", 2)[1])
		if rest == "" {
			break
		}
		if rest != "[continue at offset "+strconv.Itoa(i+1)+"]" {
			t.Fatal(rest)
		}
	}
	if joined.String() != strings.ReplaceAll(original, "\n", "") {
		t.Fatal("missing bytes across pages")
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(resultDir, "elsewhere"), p); err != nil {
		t.Fatal(err)
	}
	if ownRead(&asess{id: "owner"}, tc) || !strings.Contains(cachedResultRead(args, "owner"), "No saved") {
		t.Fatal("symlink accepted")
	}
}

func TestResultCapBoundariesAndExpiry(t *testing.T) {
	isolatedResults(t)
	body := func(typ, txt string) string {
		return stringify(obj{{"result", obj{{"content", []any{obj{{"type", typ}, {"text", txt}}}}}}})
	}
	fold := func(raw, owner string) string {
		return stringify(foldResultBody(mustParse(t, raw).(obj), owner))
	}
	large := strings.Repeat("x", resultCap+1)
	for _, c := range []struct{ typ, text, owner string }{{"text", large, ""}, {"text", large[1:], "s"}, {"image", large, "s"}} {
		before := body(c.typ, c.text)
		if fold(before, c.owner) != before {
			t.Fatal("changed passthrough")
		}
	}
	before := body("text", large)
	cap := resultCap
	resultCap = 0
	if fold(before, "s") != before {
		t.Fatal("disabled")
	}
	resultCap = cap
	if fold(before, "s") == before {
		t.Fatal("cap+1 not folded")
	}
	files, _ := os.ReadDir(resultDir)
	path := filepath.Join(resultDir, files[0].Name())
	unrelated := filepath.Join(resultDir, "unrelated.txt")
	now := time.Now()
	old := now.Add(-25 * time.Hour)
	if err := os.WriteFile(unrelated, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, unrelated} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	sweepResults(now.Add(2 * time.Hour))
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("expired result survived")
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal(err)
	}
	resultDir = unrelated
	if fold(before, "s") != before {
		t.Fatal("cache failure lost original")
	}
}

// Deciding whether a read targets the result cache must not stat the tool-supplied
// directory: on Windows that could reach out to a UNC share. A link to the cache
// directory is therefore not recognized as the cache.
func TestResultDirIsMatchedByPathOnly(t *testing.T) {
	isolatedResults(t)
	if err := os.MkdirAll(resultDir, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "cache-link")
	if err := os.Symlink(resultDir, link); err != nil {
		t.Fatal(err)
	}
	if !isResultDir(resultDir) || isResultDir(link) {
		t.Fatalf("by path: %v, via link: %v", isResultDir(resultDir), isResultDir(link))
	}
}

// When the configured cache path runs through a symlink, a read that names the
// resolved directory is still the cache. Only the trusted configured path is resolved.
func TestResultDirMatchesTheResolvedConfiguredPath(t *testing.T) {
	isolatedResults(t)
	base, err := filepath.EvalSymlinks(t.TempDir()) // macOS: /var -> /private/var
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	resultDir = link
	if !isResultDir(link) || !isResultDir(real) {
		t.Fatalf("configured: %v, resolved: %v", isResultDir(link), isResultDir(real))
	}
}
