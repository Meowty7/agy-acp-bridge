package main

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The cases (edge inputs, symlinks that escape the brain dir, empty file, offset past the
// end, a line longer than the cap, ...) and their answers come from running proxy.mjs's
// spillRead on the same fixture tree with AGY_PROXY_SPILL_READ_MAX=1000.
func TestSpillRead(t *testing.T) {
	exp := loadExpected(t).Spill
	dir := t.TempDir()
	brain, tmp := filepath.Join(dir, "brain"), filepath.Join(dir, "tmp")
	fill := strings.NewReplacer("{BRAIN}", brain, "{TMP}", tmp).Replace
	for _, f := range exp.Files {
		data := []byte(f.Text)
		if f.Hex != "" {
			data, _ = hex.DecodeString(f.Hex)
		}
		p := fill(f.Path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range exp.Symlinks {
		p := fill(s.Path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(fill(s.Target), p); err != nil {
			t.Fatal(err)
		}
	}
	savedBrain, savedMax := brainDir, spillMax
	defer func() { brainDir, spillMax = savedBrain, savedMax }()
	brainDir, spillMax = brain, 1000

	for _, c := range exp.Cases {
		t.Run(c.Name, func(t *testing.T) {
			got, ok := spillRead(mustParse(t, fill(c.Args)), "")
			switch {
			case c.Want == nil && ok:
				t.Errorf("answered locally with %q; the call must be bridged", got)
			case c.Want != nil && !ok:
				t.Errorf("not answered locally; want %q", *c.Want)
			case c.Want != nil && got != *c.Want:
				t.Errorf("\n got %q\nwant %q", got, *c.Want)
			}
			if ok && len(got) > 1000 {
				t.Errorf("reply is %d bytes, over the cap", len(got))
			}
		})
	}
}

// proxy.mjs resolves the brain dir itself with realpathSync, so a brain dir that is a
// symlink still serves the files under it.
func TestSpillReadWithSymlinkedBrainDir(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	file := filepath.Join(real, "c", ".system_generated", "steps", "1", "output.txt")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(file, []byte("one\n"), 0o644)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	saved := brainDir
	defer func() { brainDir = saved }()
	brainDir = link
	for _, p := range []string{file, filepath.Join(link, "c", ".system_generated", "steps", "1", "output.txt")} {
		if got, ok := spillRead(mustParse(t, `{"path":"`+p+`"}`), ""); !ok || got != "1: one\n[lines 1-1 of 1]" {
			t.Errorf("%s: %q %v", p, got, ok)
		}
	}
}

func TestExistingBrainReadUsesACPResultCap(t *testing.T) {
	oldDir, oldMode, oldCap := brainDir, acpMode, resultCap
	defer func() { brainDir, acpMode, resultCap = oldDir, oldMode, oldCap }()
	brainDir, acpMode, resultCap = t.TempDir(), true, 512
	p := filepath.Join(brainDir, "s", ".system_generated", "steps", "1", "output.txt")
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Repeat("word\n", 400)), 0600); err != nil {
		t.Fatal(err)
	}
	if page, ok := spillRead(obj{{"path", p}}, ""); !ok || len(page) > resultCap || !strings.Contains(page, "continue at offset") {
		t.Fatal(page)
	}
}

// A path is matched against the brain dir before anything on disk is touched, so a
// tool-supplied path elsewhere (a UNC share on Windows) is never resolved. A link
// outside the brain dir is therefore not served locally, even if it points inside.
func TestSpillReadChecksPathBeforeResolvingIt(t *testing.T) {
	saved := brainDir
	defer func() { brainDir = saved }()
	brainDir = t.TempDir()
	file := filepath.Join(brainDir, "s", ".system_generated", "steps", "1", "output.txt")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("one\n"), 0o600)
	link := filepath.Join(t.TempDir(), "elsewhere.txt")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if got, ok := spillRead(obj{{"path", link}}, "s"); ok {
		t.Fatalf("link outside the brain dir answered locally: %q", got)
	}
	if got, ok := spillRead(obj{{"path", file}}, "s"); !ok || !strings.HasPrefix(got, "1: one") {
		t.Fatalf("own spill: %q %v", got, ok)
	}
}

// A saved output belongs to the ACP session it was written for. Another session gets
// a local refusal rather than the file, and the read is not passed on to the client.
func TestSpillReadIsScopedToItsSession(t *testing.T) {
	saved := brainDir
	defer func() { brainDir = saved }()
	brainDir = t.TempDir()
	file := filepath.Join(brainDir, "owner", ".system_generated", "steps", "1", "output.txt")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("secret\n"), 0o600)
	got, ok := spillRead(obj{{"path", file}}, "other")
	if !ok || strings.Contains(got, "secret") {
		t.Fatalf("cross-session read: %q %v", got, ok)
	}
	if got, ok := spillRead(obj{{"path", file}}, "owner"); !ok || !strings.Contains(got, "secret") {
		t.Fatalf("owner read: %q %v", got, ok)
	}
}
