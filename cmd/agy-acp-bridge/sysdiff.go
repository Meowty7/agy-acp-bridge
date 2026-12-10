package main

import (
	"slices"
	"strings"
)

type diffOpKind uint8

const (
	diffEqual diffOpKind = iota
	diffDelete
	diffInsert
)

type diffOp struct {
	kind diffOpKind
	line string
	oldI int
	newI int
}

func splitSysLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// diffLines computes a minimal line-level edit script from oldLines to newLines.
func diffLines(oldLines, newLines []string) []diffOp {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	ops := make([]diffOp, 0, len(oldLines)+len(newLines))
	for i := 0; i < prefix; i++ {
		ops = append(ops, diffOp{kind: diffEqual, line: oldLines[i], oldI: i, newI: i})
	}

	midA := oldLines[prefix : len(oldLines)-suffix]
	midB := newLines[prefix : len(newLines)-suffix]
	var mid []diffOp
	switch {
	case len(midA) == 0:
		for j, l := range midB {
			mid = append(mid, diffOp{kind: diffInsert, line: l, oldI: 0, newI: j})
		}
	case len(midB) == 0:
		for i, l := range midA {
			mid = append(mid, diffOp{kind: diffDelete, line: l, oldI: i, newI: 0})
		}
	default:
		var ok bool
		if mid, ok = diffMyers(midA, midB, 512); !ok {
			mid = diffLCS(midA, midB)
		}
	}
	for _, op := range mid {
		op.oldI += prefix
		op.newI += prefix
		ops = append(ops, op)
	}

	oldTail := len(oldLines) - suffix
	newTail := len(newLines) - suffix
	for i := 0; i < suffix; i++ {
		ops = append(ops, diffOp{kind: diffEqual, line: oldLines[oldTail+i], oldI: oldTail + i, newI: newTail + i})
	}
	return ops
}

func diffMyers(a, b []string, maxD int) ([]diffOp, bool) {
	n, m := len(a), len(b)
	limit := min(n+m, maxD)
	offset := limit
	v := make([]int, 2*limit+1)
	trace := make([][]int, 0, min(limit, 64)+1)
	for d := 0; d <= limit; d++ {
		snap := make([]int, 2*d+1)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			snap[k+d] = x
			if x == n && y == m {
				trace = append(trace, snap)
				return backtrackMyers(a, b, trace), true
			}
		}
		trace = append(trace, snap)
	}
	return nil, false
}

func backtrackMyers(a, b []string, trace [][]int) []diffOp {
	x, y := len(a), len(b)
	rev := make([]diffOp, 0, max(x, y)+len(trace))
	for d := len(trace) - 1; d > 0; d-- {
		prev := trace[d-1]
		k := x - y
		var prevK int
		if k == -d || (k != d && prev[k-1+(d-1)] < prev[k+1+(d-1)]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := prev[prevK+(d-1)]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, diffOp{kind: diffEqual, line: a[x], oldI: x, newI: y})
		}
		if x == prevX {
			y--
			rev = append(rev, diffOp{kind: diffInsert, line: b[y], oldI: x, newI: y})
		} else {
			x--
			rev = append(rev, diffOp{kind: diffDelete, line: a[x], oldI: x, newI: y})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, diffOp{kind: diffEqual, line: a[x], oldI: x, newI: y})
	}
	slices.Reverse(rev)
	return rev
}

func diffLCS(a, b []string) []diffOp {
	n, m := len(a), len(b)
	cols := m + 1
	dp := make([]int32, (n+1)*cols)
	for i := n - 1; i >= 0; i-- {
		row, nextRow, ai := i*cols, (i+1)*cols, a[i]
		for j := m - 1; j >= 0; j-- {
			if ai == b[j] {
				dp[row+j] = dp[nextRow+j+1] + 1
			} else if dp[nextRow+j] >= dp[row+j+1] {
				dp[row+j] = dp[nextRow+j]
			} else {
				dp[row+j] = dp[row+j+1]
			}
		}
	}
	ops := make([]diffOp, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			ops = append(ops, diffOp{kind: diffEqual, line: a[i], oldI: i, newI: j})
			i++
			j++
		} else if dp[(i+1)*cols+j] >= dp[i*cols+j+1] {
			ops = append(ops, diffOp{kind: diffDelete, line: a[i], oldI: i, newI: j})
			i++
		} else {
			ops = append(ops, diffOp{kind: diffInsert, line: b[j], oldI: i, newI: j})
			j++
		}
	}
	for i < n {
		ops = append(ops, diffOp{kind: diffDelete, line: a[i], oldI: i, newI: j})
		i++
	}
	for j < m {
		ops = append(ops, diffOp{kind: diffInsert, line: b[j], oldI: i, newI: j})
		j++
	}
	return ops
}

func markdownHeadings(lines []string) []string {
	headings := make([]string, len(lines)+1)
	cur := ""
	inFence := false
	for i, line := range lines {
		headings[i] = cur
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if !inFence && isMarkdownHeading(line) {
			cur = line
		}
	}
	headings[len(lines)] = cur
	return headings
}

func isMarkdownHeading(line string) bool {
	return strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "### ")
}

func formatSystemDiff(oldText, newText string) (msg string, changedLines int, changedChars int) {
	oldLines := splitSysLines(oldText)
	newLines := splitSysLines(newText)
	ops := diffLines(oldLines, newLines)
	headings := markdownHeadings(newLines)

	type block struct {
		heading string
		lines   []string
	}
	var removed, added []block
	for i := 0; i < len(ops); {
		if ops[i].kind == diffEqual {
			i++
			continue
		}
		pos := ops[i].newI
		var delLines, insLines []string
		for i < len(ops) && ops[i].kind != diffEqual {
			if ops[i].kind == diffDelete {
				delLines = append(delLines, ops[i].line)
				changedLines++
				changedChars += len(ops[i].line)
			} else {
				insLines = append(insLines, ops[i].line)
				changedLines++
				changedChars += len(ops[i].line)
			}
			i++
		}
		h := headings[pos]
		if len(delLines) > 0 {
			removed = append(removed, block{heading: h, lines: delLines})
		}
		if len(insLines) > 0 {
			added = append(added, block{heading: h, lines: insLines})
		}
	}

	var b strings.Builder
	b.WriteString("System (changes to the earlier instructions; everything else is unchanged):")
	writeBlocks := func(title string, blocks []block) {
		if len(blocks) == 0 {
			return
		}
		b.WriteByte('\n')
		b.WriteString(title)
		for _, blk := range blocks {
			if blk.heading != "" {
				b.WriteString("\n(under \"")
				b.WriteString(blk.heading)
				b.WriteString("\")")
			}
			for _, l := range blk.lines {
				b.WriteByte('\n')
				b.WriteString(l)
			}
		}
	}
	writeBlocks("Removed:", removed)
	writeBlocks("Added:", added)
	return b.String(), changedLines, changedChars
}
