package main

// agy saves oversized tool results under its brain dir and reads them back through the
// bridged read tool; those reads are answered here, straight from disk.

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var (
	brainDir  = envStr("AGY_PROXY_BRAIN_DIR", filepath.Join(homeDir(), ".gemini", "antigravity-cli", "brain"))
	spillMax  = spillBudget(envNum("AGY_PROXY_SPILL_READ_MAX", 8000))
	spillPath = regexp.MustCompile(`^([^/]+)/\.system_generated/steps/\d+/output\.txt$`)
	// spillShape also matches other spellings, which name the same file on
	// case-insensitive filesystems; it is only used to refuse reads.
	spillShape  = regexp.MustCompile(`(?i)^([^/]+)/\.system_generated/steps/\d+/output\.txt$`)
	spillDenied = "No saved output for this session at that path."
)

// realpath resolves like Node's realpathSync: `..` is collapsed lexically, then symlinks.
func realpath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func fileURLToPath(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" {
		return "", errors.New("not a file URL")
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", errors.New("file URL host must be localhost or empty")
	}
	escaped := strings.ToLower(u.EscapedPath())
	if strings.Contains(escaped, "%2f") {
		return "", errors.New("file URL must not include encoded / characters")
	}
	if runtime.GOOS == "windows" {
		p := filepath.FromSlash(strings.TrimPrefix(u.Path, "/"))
		if strings.Contains(escaped, "%5c") || !filepath.IsAbs(p) {
			return "", errors.New("file URL must include an absolute drive path")
		}
		return p, nil
	}
	return u.Path, nil
}

// spillBudget turns AGY_PROXY_SPILL_READ_MAX into a whole byte count large enough for a
// line plus its trailer; anything else falls back to the default.
func spillBudget(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 256 {
		return 8000
	}
	return math.Min(math.Floor(v), math.MaxInt32)
}

// pathOS selects the filesystem's path rules; tests set it to check other platforms.
var pathOS = runtime.GOOS

// pathKey spells a path the way the filesystem compares it, without touching the disk:
// Windows drops the \\?\ prefix in front of a drive letter (filepath.Rel already ignores
// case there), and macOS, whose default volumes are case-insensitive, lowercases.
func pathKey(p string) string {
	switch pathOS {
	case "windows":
		return localWindowsPath(p)
	case "darwin":
		return strings.ToLower(p)
	}
	return p
}

// localWindowsPath drops the \\?\ prefix in front of a drive letter; other forms, such
// as \\?\UNC\, are left alone.
func localWindowsPath(p string) string {
	if pathOS == "windows" && strings.HasPrefix(p, `\\?\`) && len(p) >= 6 && p[5] == ':' {
		return p[4:]
	}
	return p
}

var (
	shortNamePart = regexp.MustCompile(`~[0-9]`)
	// Windows shortens every long component (.system_generated too); this tail survives.
	spillTail = regexp.MustCompile(`(?i)/steps/\d+/output\.txt$`)
)

// hasShortName reports a Windows 8.3 component (such as JOHNDO~1), which names the same
// file as its long form but cannot be matched by comparing paths.
func hasShortName(p string) bool {
	for _, part := range strings.FieldsFunc(p, func(r rune) bool { return r == '\\' || r == '/' }) {
		if shortNamePart.MatchString(part) {
			return true
		}
	}
	return false
}

// shortNameSpill: on Windows, a saved-output path spelled with short names. Its owner
// cannot be told without resolving it, so it is refused rather than passed on.
func shortNameSpill(p string) bool {
	return pathOS == "windows" && hasShortName(p) && spillTail.MatchString(strings.ReplaceAll(p, `\`, "/"))
}

// sameOwner compares session directory names the way the filesystem does.
func sameOwner(dir, owner string) bool {
	if pathOS == "windows" || pathOS == "darwin" {
		return strings.EqualFold(dir, owner)
	}
	return dir == owner
}

// within reports whether p lies under dir by its path alone, without touching the disk.
func within(dir, p string) bool {
	rel, err := filepath.Rel(pathKey(dir), pathKey(p))
	return err == nil && filepath.IsLocal(rel)
}

// spillRead answers a read of a saved-output file, or reports false so the call is bridged.
// With an owner (the ACP session), another session's saved output is refused locally, with
// isErr set so the client sees a failed read.
func spillRead(args any, owner string) (text string, handled, isErr bool) {
	raw, ok := get(args, "path").(string)
	if !ok || raw == "" {
		return "", false, false
	}
	p := raw
	if strings.HasPrefix(raw, "file://") {
		var err error
		if p, err = fileURLToPath(raw); err != nil {
			return "", false, false
		}
	}
	brainAbs, err := filepath.Abs(brainDir)
	if err != nil {
		return "", false, false
	}
	brain, err := realpath(brainDir)
	if err != nil {
		return "", false, false
	}
	// Decide by the path first: resolving an arbitrary tool-supplied path could reach a
	// network share on Windows before it is rejected.
	if p, err = filepath.Abs(p); err != nil {
		return "", false, false
	}
	p = localWindowsPath(p)
	var lexical string
	switch {
	case within(brainAbs, p):
		lexical, _ = filepath.Rel(pathKey(brainAbs), pathKey(p))
	case within(brain, p):
		lexical, _ = filepath.Rel(pathKey(brain), pathKey(p))
	case owner != "" && shortNameSpill(p):
		return spillDenied, true, true
	default:
		return "", false, false
	}
	// Refuse another session's saved output before touching the disk, so a file that does
	// not exist yet, or a differently cased spelling of one, is not passed to the client.
	if m := spillShape.FindStringSubmatch(filepath.ToSlash(lexical)); owner != "" && m != nil && !sameOwner(m[1], owner) {
		return spillDenied, true, true
	}
	real, err := realpath(p)
	if err != nil {
		return "", false, false
	}
	rel, err := filepath.Rel(brain, real)
	if err != nil || !filepath.IsLocal(rel) || !spillPath.MatchString(filepath.ToSlash(rel)) {
		return "", false, false
	}
	if owner != "" && !sameOwner(spillPath.FindStringSubmatch(filepath.ToSlash(rel))[1], owner) {
		return spillDenied, true, true
	}
	data, err := os.ReadFile(real)
	if err != nil {
		return "", false, false
	}
	budget := spillMax
	if acpMode && resultCap > 0 {
		budget = min(budget, float64(resultCap))
	}
	lines := strings.Split(utf8Lossy(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	total := len(lines)
	startF := math.Max(1, orDefault(math.Trunc(jsNumber(get(args, "offset"))), 1))
	limit := math.Max(1, orDefault(math.Trunc(jsNumber(get(args, "limit"))), 2000))
	if total == 0 || startF > float64(total) {
		return fmt.Sprintf("[no lines at offset %s; the file has %d lines]", jsNum(startF), total), true, false
	}
	start := int(startF)
	trailer := func(first, last int, note string) string {
		if last < total {
			return fmt.Sprintf("[lines %d-%d of %d%s; continue at offset %d]", first, last, total, note, last+1)
		}
		return fmt.Sprintf("[lines %d-%d of %d%s]", first, last, total, note)
	}
	var body strings.Builder
	last := start - 1
	end := int(math.Min(float64(total), startF-1+limit))
	for i := start - 1; i < end; i++ {
		piece := fmt.Sprintf("%d: %s\n", i+1, lines[i])
		t := trailer(start, i+1, "")
		if float64(body.Len()+len(piece)+len(t)) > budget {
			break
		}
		body.WriteString(piece)
		last = i + 1
	}
	if last < start {
		// one line longer than the whole cap: cut it on a character boundary and say so,
		// or the model takes the fragment for the whole line
		t := trailer(start, start, fmt.Sprintf("; line %d was cut short", start))
		buf := []byte(fmt.Sprintf("%d: %s", start, lines[start-1]))
		cutF := math.Max(0, budget-float64(len(t))-1)
		cut := 0
		if !math.IsNaN(cutF) {
			cut = int(math.Min(cutF, float64(len(buf))))
			if cutF == math.Trunc(cutF) {
				for cut > 0 && cut < len(buf) && buf[cut]&0xC0 == 0x80 {
					cut--
				}
			}
		}
		return utf8Lossy(buf[:cut]) + "\n" + t, true, false
	}
	return body.String() + trailer(start, last, ""), true, false
}

// orDefault is `f || def`.
func orDefault(f, def float64) float64 {
	if f == 0 || math.IsNaN(f) {
		return def
	}
	return f
}
