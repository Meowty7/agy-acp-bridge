package main

import (
	"encoding/hex"
	"math"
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
			got, ok, _ := spillRead(mustParse(t, fill(c.Args)), "")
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
	// Start from the resolved temp dir: on macOS /var is itself a link to /private/var,
	// and a path through a third, unconfigured link is deliberately not resolved.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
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
		if got, ok, _ := spillRead(mustParse(t, `{"path":"`+p+`"}`), ""); !ok || got != "1: one\n[lines 1-1 of 1]" {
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
	if page, ok, _ := spillRead(obj{{"path", p}}, ""); !ok || len(page) > resultCap || !strings.Contains(page, "continue at offset") {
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
	if got, ok, _ := spillRead(obj{{"path", link}}, "s"); ok {
		t.Fatalf("link outside the brain dir answered locally: %q", got)
	}
	if got, ok, _ := spillRead(obj{{"path", file}}, "s"); !ok || !strings.HasPrefix(got, "1: one") {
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
	got, ok, _ := spillRead(obj{{"path", file}}, "other")
	if !ok || strings.Contains(got, "secret") {
		t.Fatalf("cross-session read: %q %v", got, ok)
	}
	if got, ok, _ := spillRead(obj{{"path", file}}, "owner"); !ok || !strings.Contains(got, "secret") {
		t.Fatalf("owner read: %q %v", got, ok)
	}
}

// Another session's saved output is refused by its path alone: before anything is
// resolved, even when the file does not exist yet, and with the reply marked an error.
func TestSpillReadRefusesForeignSessionsByPath(t *testing.T) {
	saved := brainDir
	defer func() { brainDir = saved }()
	brainDir = t.TempDir()
	missing := filepath.Join(brainDir, "other", ".system_generated", "steps", "7", "output.txt")
	upper := filepath.Join(brainDir, "other", ".system_generated", "steps", "7", "OUTPUT.TXT")
	for _, p := range []string{missing, upper} {
		got, ok, isErr := spillRead(obj{{"path", p}}, "owner")
		if !ok || !isErr || !strings.Contains(got, "No saved output") {
			t.Errorf("%s: %q handled=%v isErr=%v", filepath.Base(p), got, ok, isErr)
		}
	}
	own := filepath.Join(brainDir, "owner", ".system_generated", "steps", "1", "output.txt")
	os.MkdirAll(filepath.Dir(own), 0o700)
	os.WriteFile(own, []byte("mine\n"), 0o600)
	if got, ok, isErr := spillRead(obj{{"path", own}}, "owner"); !ok || isErr || !strings.Contains(got, "mine") {
		t.Errorf("own read: %q handled=%v isErr=%v", got, ok, isErr)
	}
}

// A relative brain dir (AGY_PROXY_BRAIN_DIR=./brain) still matches absolute paths.
func TestSpillReadWithRelativeBrainDir(t *testing.T) {
	saved := brainDir
	defer func() { brainDir = saved }()
	dir := t.TempDir()
	t.Chdir(dir)
	brainDir = "brain"
	file := filepath.Join(dir, "brain", "s", ".system_generated", "steps", "1", "output.txt")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("rel\n"), 0o600)
	if got, ok, _ := spillRead(obj{{"path", file}}, "s"); !ok || !strings.Contains(got, "rel") {
		t.Errorf("%q handled=%v", got, ok)
	}
}

// AGY_PROXY_SPILL_READ_MAX must be a usable whole byte count: NaN, infinite, fractional,
// and too-small values would defeat the cap or leave saved output unreadable.
func TestSpillBudgetIsValidated(t *testing.T) {
	for in, want := range map[float64]float64{math.NaN(): 8000, math.Inf(1): 8000, 100: 8000, 1000.7: 1000, 8000: 8000} {
		if got := spillBudget(in); got != want {
			t.Errorf("spillBudget(%v) = %v, want %v", in, got, want)
		}
	}
}
