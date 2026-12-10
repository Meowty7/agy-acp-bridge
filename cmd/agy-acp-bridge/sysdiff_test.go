package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func lcsLenOracle(a, b []string) int {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	return dp[0][0]
}

func TestDiffLinesUnit(t *testing.T) {
	cases := []struct {
		name     string
		oldText  string
		newText  string
		wantDels []string
		wantIns  []string
	}{
		{
			name:     "empty_to_text",
			oldText:  "",
			newText:  "alpha\nbeta",
			wantDels: nil,
			wantIns:  []string{"alpha", "beta"},
		},
		{
			name:     "text_to_empty",
			oldText:  "alpha\nbeta",
			newText:  "",
			wantDels: []string{"alpha", "beta"},
			wantIns:  nil,
		},
		{
			name:     "insert_start_middle_end",
			oldText:  "b\nd",
			newText:  "a\nb\nc\nd\ne",
			wantDels: nil,
			wantIns:  []string{"a", "c", "e"},
		},
		{
			name:     "delete_start_middle_end",
			oldText:  "a\nb\nc\nd\ne",
			newText:  "b\nd",
			wantDels: []string{"a", "c", "e"},
			wantIns:  nil,
		},
		{
			name:     "replacement",
			oldText:  "keep1\nold1\nold2\nkeep2",
			newText:  "keep1\nnew1\nkeep2",
			wantDels: []string{"old1", "old2"},
			wantIns:  []string{"new1"},
		},
		{
			name:     "repeated_lines_middle",
			oldText:  "a\nb\na",
			newText:  "a\nc\na",
			wantDels: []string{"b"},
			wantIns:  []string{"c"},
		},
		{
			name:     "repeated_lines_shift",
			oldText:  "a\na\nb",
			newText:  "a\nb\na",
			wantDels: []string{"a"},
			wantIns:  []string{"a"},
		},
		{
			name:     "repeated_collapse_and_expand",
			oldText:  "x\nx\nx",
			newText:  "x",
			wantDels: []string{"x", "x"},
			wantIns:  nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oldLines := splitSysLines(tc.oldText)
			newLines := splitSysLines(tc.newText)
			ops := diffLines(oldLines, newLines)

			var gotOld, gotNew, dels, ins []string
			for _, op := range ops {
				switch op.kind {
				case diffEqual:
					gotOld = append(gotOld, op.line)
					gotNew = append(gotNew, op.line)
				case diffDelete:
					gotOld = append(gotOld, op.line)
					dels = append(dels, op.line)
				case diffInsert:
					gotNew = append(gotNew, op.line)
					ins = append(ins, op.line)
				}
			}
			if !slices.Equal(gotOld, oldLines) {
				t.Errorf("reconstructed old = %v, want %v", gotOld, oldLines)
			}
			if !slices.Equal(gotNew, newLines) {
				t.Errorf("reconstructed new = %v, want %v", gotNew, newLines)
			}
			if !slices.Equal(dels, tc.wantDels) {
				t.Errorf("dels = %v, want %v", dels, tc.wantDels)
			}
			if !slices.Equal(ins, tc.wantIns) {
				t.Errorf("ins = %v, want %v", ins, tc.wantIns)
			}
			wantEdits := len(oldLines) + len(newLines) - 2*lcsLenOracle(oldLines, newLines)
			if len(dels)+len(ins) != wantEdits {
				t.Errorf("non-minimal diff: got %d edits, want %d", len(dels)+len(ins), wantEdits)
			}
		})
	}
}

func TestFormatSystemDiff(t *testing.T) {
	t.Run("contiguous_blocks_and_sections", func(t *testing.T) {
		oldText := strings.Join([]string{
			"top-unchanged",
			"# Main",
			"intro",
			"```bash",
			"# shell comment not a heading",
			"echo hi",
			"```",
			"## Algo",
			"old-1",
			"old-2",
			"stay",
			"### Sub",
			"sub-old",
		}, "\n")
		newText := strings.Join([]string{
			"top-added",
			"top-unchanged",
			"# Main",
			"intro",
			"```bash",
			"# shell comment not a heading",
			"echo hi",
			"```",
			"in-fence-area",
			"## Algo",
			"new-1",
			"new-2",
			"stay",
			"### Sub",
			"sub-new",
		}, "\n")

		got, lines, chars := formatSystemDiff(oldText, newText)
		want := strings.Join([]string{
			"System (changes to the earlier instructions; everything else is unchanged):",
			"Removed:",
			`(under "## Algo")`,
			"old-1",
			"old-2",
			`(under "### Sub")`,
			"sub-old",
			"Added:",
			"top-added",
			`(under "# Main")`,
			"in-fence-area",
			`(under "## Algo")`,
			"new-1",
			"new-2",
			`(under "### Sub")`,
			"sub-new",
		}, "\n")
		if got != want {
			t.Errorf("formatSystemDiff:\n got:\n%s\nwant:\n%s", got, want)
		}
		if lines != 8 {
			t.Errorf("changedLines = %d, want 8", lines)
		}
		wantChars := len("old-1") + len("old-2") + len("sub-old") +
			len("top-added") + len("in-fence-area") + len("new-1") + len("new-2") + len("sub-new")
		if chars != wantChars {
			t.Errorf("changedChars = %d, want %d", chars, wantChars)
		}
	})

	t.Run("added_only_and_removed_only", func(t *testing.T) {
		addedMsg, lines, _ := formatSystemDiff("a\nb", "a\nb\nc")
		if addedMsg != "System (changes to the earlier instructions; everything else is unchanged):\nAdded:\nc" || lines != 1 {
			t.Errorf("added only = %q (%d)", addedMsg, lines)
		}
		removedMsg, lines, _ := formatSystemDiff("a\nb\nc", "a\nb")
		if removedMsg != "System (changes to the earlier instructions; everything else is unchanged):\nRemoved:\nc" || lines != 1 {
			t.Errorf("removed only = %q (%d)", removedMsg, lines)
		}
	})

	t.Run("large_diff_exercises_lcs_fallback", func(t *testing.T) {
		var a, b []string
		for i := 0; i < 300; i++ {
			a = append(a, fmt.Sprintf("old-%d", i))
			b = append(b, fmt.Sprintf("new-%d", i))
		}
		ops := diffLines(a, b)
		var gotOld, gotNew []string
		for _, op := range ops {
			if op.kind != diffInsert {
				gotOld = append(gotOld, op.line)
			}
			if op.kind != diffDelete {
				gotNew = append(gotNew, op.line)
			}
		}
		if !slices.Equal(gotOld, a) || !slices.Equal(gotNew, b) {
			t.Fatalf("LCS fallback failed reconstruction")
		}
	})
}

func TestSysCacheLRU(t *testing.T) {
	mu.Lock()
	clearSysCache()
	t.Cleanup(func() {
		mu.Lock()
		clearSysCache()
		mu.Unlock()
	})

	// Mismatched hash/text is ignored; empty string with sha("") is valid.
	rememberSys("bogus", "not matching")
	if _, ok := lookupSys("bogus"); ok {
		t.Fatal("rememberSys stored mismatched hash/text")
	}
	rememberSys(sha(""), "")
	if got, ok := lookupSys(sha("")); !ok || got != "" {
		t.Fatalf("empty text lookup = (%q, %v), want (\"\", true)", got, ok)
	}

	clearSysCache()
	hashes := make([]string, sysCacheMax+1)
	for i := 0; i < sysCacheMax; i++ {
		txt := fmt.Sprintf("sys-%02d", i)
		hashes[i] = sha(txt)
		rememberSys(hashes[i], txt)
	}
	// Touch entry 0 so entry 1 becomes least recently used.
	if got, ok := lookupSys(hashes[0]); !ok || got != "sys-00" {
		t.Fatalf("lookupSys(0) = (%q, %v)", got, ok)
	}
	txt32 := "sys-32"
	hashes[sysCacheMax] = sha(txt32)
	rememberSys(hashes[sysCacheMax], txt32)

	if len(sysTexts) != sysCacheMax || len(sysOrder) != sysCacheMax {
		t.Fatalf("cache size = %d/%d, want %d", len(sysTexts), len(sysOrder), sysCacheMax)
	}
	if _, ok := lookupSys(hashes[1]); ok {
		t.Fatal("expected least-recently-used entry 1 to be evicted")
	}
	if got, ok := lookupSys(hashes[0]); !ok || got != "sys-00" {
		t.Fatalf("expected touched entry 0 to remain, got (%q, %v)", got, ok)
	}
	if got, ok := lookupSys(hashes[sysCacheMax]); !ok || got != txt32 {
		t.Fatalf("expected newest entry to remain, got (%q, %v)", got, ok)
	}
	mu.Unlock()

	// Clearing cache triggers unknown_previous on resumePrompt.
	logs := captureLog(t)
	mu.Lock()
	clearSysCache()
	found := &conv{id: "c1", model: "m", sys: sha("old")}
	prompt := resumePrompt(found, sha("new"), "new", []any{obj{{"role", "user"}, {"content", "hi"}}})
	mu.Unlock()
	if !strings.HasPrefix(prompt, "System (updated instructions, replace the earlier ones): new\n\n") {
		t.Errorf("expected full prompt after clearSysCache, got %q", prompt)
	}
	if !strings.Contains(logs(), "system changed: sent full chars=3 reason=unknown_previous") {
		t.Errorf("expected unknown_previous log, got %q", logs())
	}
}

func TestACPTrimmedSystemPromptCached(t *testing.T) {
	logs := captureLog(t)
	e := startACP(t, "AGY_PROXY_ACP_LEAN", "1", "FAKE_LAZY_TOOLS", "1")
	skillsBlock := "<available_skills>\n<skill><id>skill-one</id><description>" + strings.Repeat("verbose ", 40) + "</description></skill>\n</available_skills>"
	sys1 := sysPromptSample() + "\n" + skillsBlock
	sys2 := sys1 + "\nMEMORY REMINDER: TRIM_TEST_123"
	u1, a1, u2 := um("MODE:echo <<one>>"), am("one"), um("MODE:echo <<two>>")

	e.post("k-trim", body("["+sysMsg(sys1)+","+u1+"]", toolsA))
	e.post("k-trim", body("["+sysMsg(sys2)+","+u1+","+a1+","+u2+"]", toolsA))

	p2 := promptTexts(e)[1]
	if !strings.Contains(p2, "System (changes to the earlier instructions; everything else is unchanged):") || !strings.Contains(p2, "MEMORY REMINDER: TRIM_TEST_123") {
		t.Errorf("expected diff on trimmed system prompt, got %q", p2)
	}
	if strings.Contains(p2, "UNIQUE_BODY_TOKEN_ALPHA_918273") || strings.Contains(p2, "verbose ") {
		t.Errorf("diff leaked trimmed/unchanged content: %q", p2)
	}
	if !strings.Contains(logs(), "system changed: sent diff lines=1 ") {
		t.Errorf("expected sent diff lines=1, got:\n%s", logs())
	}
}
