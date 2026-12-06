package main

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Path rules follow the platform's filesystem, decided by pathOS so the macOS and
// Windows rules can be checked on any runner.
func withPathOS(t *testing.T, goos string) {
	saved := pathOS
	pathOS = goos
	t.Cleanup(func() { pathOS = saved })
}

func TestWithinFoldsCaseOnDarwinOnly(t *testing.T) {
	dir, p := "/Users/x/.gemini/brain", "/Users/x/.Gemini/brain/s/.system_generated/steps/1/output.txt"
	withPathOS(t, "linux")
	if runtime.GOOS != "windows" && within(dir, p) { // filepath.Rel itself folds case on Windows
		t.Error("linux: a different case is a different directory")
	}
	withPathOS(t, "darwin")
	if !within(dir, p) {
		t.Error("darwin: default volumes are case-insensitive")
	}
}

func TestWindowsPathSpellings(t *testing.T) {
	withPathOS(t, "windows")
	if got := pathKey(`\\?\C:\Users\u\brain`); got != `C:\Users\u\brain` {
		t.Errorf("extended-length prefix kept: %q", got)
	}
	if got := pathKey(`\\?\UNC\srv\share`); got != `\\?\UNC\srv\share` {
		t.Errorf("UNC form must not become a local path: %q", got)
	}
	short := `C:\Users\JOHNDO~1\GEMINI~1\ANTIGR~1\brain\other\SYSTEM~1\steps\1\output.txt`
	if !hasShortName(short) || hasShortName(`C:\Users\john\.gemini\brain\x`) {
		t.Error("8.3 short-name detection")
	}
	if !shortNameSpill(short) || shortNameSpill(`C:\Users\JOHNDO~1\notes.txt`) {
		t.Error("short-name spill detection")
	}
	if !shortNameResult(`C:\Users\JOHNDO~1\AppData\Local\AGY-PR~1\spills\` + strings.Repeat("a", 40) + "-" + "11111111-2222-3333-4444-555555555555.txt") {
		t.Error("short-name result-cache detection")
	}
}

// On macOS a differently cased brain-dir spelling of another session's output is refused,
// not passed to the client.
func TestSpillReadRefusesCaseVariantRootOnDarwin(t *testing.T) {
	withPathOS(t, "darwin")
	saved := brainDir
	defer func() { brainDir = saved }()
	brainDir = t.TempDir()
	p := strings.ToUpper(brainDir) + "/other/.system_generated/steps/1/output.txt"
	if got, ok, isErr := spillRead(obj{{"path", p}}, "owner"); !ok || !isErr || got != spillDenied {
		t.Fatalf("%q handled=%v isErr=%v", got, ok, isErr)
	}
}

func TestResultDirRelativeAndCaseVariants(t *testing.T) {
	isolatedResults(t)
	if err := os.MkdirAll(resultDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Dir(resultDir))
	if !isResultDir(filepath.Base(resultDir)) {
		t.Error("a relative spelling of the cache directory")
	}
	withPathOS(t, "darwin")
	if !isResultDir(strings.ToUpper(resultDir)) {
		t.Error("darwin: a differently cased spelling")
	}
}

func TestSpillBudgetFitsInInt(t *testing.T) {
	if got := spillBudget(1e19); got != math.MaxInt32 {
		t.Errorf("spillBudget(1e19) = %v", got)
	}
}
