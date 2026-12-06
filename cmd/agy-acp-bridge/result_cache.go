package main

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var (
	resultCap       = int(envNum("AGY_PROXY_RESULT_CAP", 8800))
	resultDir       = filepath.Join(cacheHome(), "agy-proxy", "spills")
	resultName      = regexp.MustCompile(`^[a-f0-9]{40}-[a-f0-9-]{36}\.txt$`)
	resultSweepMu   sync.Mutex
	nextResultSweep time.Time
)

// One private directory, no recursive removal. On the first spill after startup
// and at most hourly thereafter, unlink only proxy-named files older than a day.
func sweepResults(now time.Time) {
	resultSweepMu.Lock()
	defer resultSweepMu.Unlock()
	if now.Before(nextResultSweep) {
		return
	}
	entries, err := os.ReadDir(resultDir)
	if err != nil {
		return
	}
	nextResultSweep = now.Add(time.Hour)
	for _, e := range entries {
		if !resultName.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) >= 24*time.Hour {
			os.Remove(filepath.Join(resultDir, e.Name()))
		}
	}
}

func saveAndFold(text, owner string, cap int) (string, error) {
	path := filepath.Join(resultDir, sha(owner)+"-"+uuid()+".txt")
	marker := "\n\n[... middle omitted. Full output saved: " + path + "]\n\n"
	room := cap - len(marker)
	if room < 2 || !filepath.IsAbs(path) {
		return "", fmt.Errorf("cannot fit absolute cache path in %d bytes", cap)
	}
	if err := os.MkdirAll(resultDir, 0700); err != nil {
		return "", err
	}
	if !privateResultDir() {
		return "", fmt.Errorf("result cache must be a private directory: %s", resultDir)
	}
	sweepResults(time.Now())
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	_, writeErr := f.WriteString(text)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		os.Remove(path)
		if writeErr != nil {
			return "", writeErr
		}
		return "", closeErr
	}
	head, tail := room/2, len(text)-(room-room/2)
	for head > 0 && !utf8.RuneStart(text[head]) {
		head--
	}
	for tail < len(text) && !utf8.RuneStart(text[tail]) {
		tail++
	}
	return text[:head] + marker + text[tail:], nil
}

// Called by the HTTP writer, outside the run mutex. The relay's OpenCode
// result has one text block. Do not serialize image blocks as text.
func foldResultBody(body obj, owner string) obj {
	if owner == "" || resultCap <= 0 {
		return body
	}
	parts, _ := get(get(body, "result"), "content").([]any)
	if len(parts) != 1 || get(parts[0], "type") != "text" {
		return body
	}
	text, ok := get(parts[0], "text").(string)
	if !ok || len(text) <= resultCap {
		return body
	}
	folded, err := saveAndFold(text, owner, resultCap)
	if err != nil {
		logf("result cache: %v; returning original text", err)
		return body
	}
	parts[0].(obj).set("text", folded)
	return body
}

func privateResultDir() bool {
	info, err := os.Lstat(resultDir)
	return err == nil && info.IsDir() && isPrivatePath(resultDir, info.Mode())
}

func ownResultPath(p, owner string) bool {
	name := filepath.Base(p)
	if owner == "" || !isResultDir(filepath.Dir(p)) || !strings.HasPrefix(name, sha(owner)+"-") || !resultName.MatchString(name) || !privateResultDir() {
		return false
	}
	info, err := os.Lstat(p)
	return err == nil && info.Mode().IsRegular() && isPrivatePath(p, info.Mode())
}

// Handle even denied/missing cache files locally rather than reissuing a
// cross-session read to OpenCode. Ordinary files are not handled here.
func resultReadPath(args any) string {
	p, _ := get(args, "path").(string)
	if strings.HasPrefix(p, "file://") {
		p, _ = fileURLToPath(p)
	}
	return filepath.Clean(p)
}

// isResultDir matches by path only, in the filesystem's spelling rules (pathKey). It
// must not stat the tool-supplied directory, which on Windows could be a UNC share. Only
// the trusted configured path is resolved, so its real spelling also matches.
func isResultDir(dir string) bool {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	same := func(root string) bool {
		rel, err := filepath.Rel(pathKey(root), pathKey(dir))
		return err == nil && rel == "."
	}
	if same(resultDir) {
		return true
	}
	real, err := realpath(resultDir)
	return err == nil && same(real)
}

// shortNameResult: on Windows, a cache-file name in a directory spelled with short names.
// It is answered locally (and refused) because the directory cannot be matched by path.
func shortNameResult(p string) bool {
	base := filepath.Base(strings.ReplaceAll(p, `\`, "/"))
	return pathOS == "windows" && hasShortName(p) && resultName.MatchString(strings.ToLower(base))
}

func isResultRead(args any) bool {
	p := resultReadPath(args)
	return isResultDir(filepath.Dir(p)) || shortNameResult(p)
}

func cachedResultRead(args any, owner string) string {
	p := resultReadPath(args)
	if !ownResultPath(p, owner) {
		return "No saved tool result for this session at that path."
	}
	f, err := openReadOnlyNoFollow(filepath.Join(resultDir, filepath.Base(p)))
	if err != nil {
		return "Saved tool result unavailable."
	}
	defer f.Close()
	budget := int(spillMax)
	if resultCap > 0 {
		budget = min(budget, resultCap)
	}
	if budget < 128 {
		return "Read budget too small."
	}
	start := math.Max(1, orDefault(math.Trunc(jsNumber(get(args, "offset"))), 1))
	count := math.Max(1, orDefault(math.Trunc(jsNumber(get(args, "limit"))), 2000))
	// Logical lines let offset reach even the middle of one huge JSON line.
	// Bound the scanner buffer and stop once this page is complete.
	width := min(2048, budget-96)
	s := bufio.NewScanner(f)
	s.Split(func(data []byte, eof bool) (int, []byte, error) {
		if i := bytes.IndexByte(data[:min(len(data), width+1)], '\n'); i >= 0 {
			return i + 1, data[:i], nil
		}
		if len(data) > width {
			i := width
			for i > 0 && !utf8.RuneStart(data[i]) {
				i--
			}
			if i == 0 {
				i = width
			}
			return i, data[:i], nil
		}
		if eof && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	var page strings.Builder
	n := 0
	for s.Scan() {
		n++
		if float64(n) < start {
			continue
		}
		line := fmt.Sprintf("%d: %s\n", n, s.Bytes())
		if float64(n)-start >= count || page.Len()+len(line)+64 > budget {
			fmt.Fprintf(&page, "[continue at offset %d]", n)
			return page.String()
		}
		page.WriteString(line)
	}
	if s.Err() != nil {
		return "Saved tool result unavailable."
	}
	if page.Len() == 0 {
		return fmt.Sprintf("[no lines at offset %s; the file has %d logical lines]", jsNum(start), n)
	}
	return page.String()
}
