// Package textdiff produces line-based diffs with context (Myers algorithm).
package textdiff

import (
	"strings"
)

type Op int

const (
	Equal Op = iota
	Insert
	Delete
)

type Line struct {
	Op   Op
	Text string
	A, B int // 1-based line numbers in old/new, 0 when absent
}

// Hunk is a run of changes with surrounding context. A nil Lines slice with
// Skipped > 0 marks an elided region.
type Hunk struct {
	Lines   []Line
	Skipped int
}

// maxEdits bounds memory: the trace is O(maxEdits²) ints.
const maxEdits = 1000

// Lines diffs a and b. ok is false when the inputs differ too much to diff
// cheaply.
func Lines(a, b string) (lines []Line, ok bool) {
	al, bl := split(a), split(b)
	// Trim common prefix/suffix; patches usually touch a few lines.
	pre := 0
	for pre < len(al) && pre < len(bl) && al[pre] == bl[pre] {
		pre++
	}
	suf := 0
	for suf < len(al)-pre && suf < len(bl)-pre && al[len(al)-1-suf] == bl[len(bl)-1-suf] {
		suf++
	}
	mid, ok := myers(al[pre:len(al)-suf], bl[pre:len(bl)-suf])
	if !ok {
		return nil, false
	}
	for i := 0; i < pre; i++ {
		lines = append(lines, Line{Op: Equal, Text: al[i]})
	}
	lines = append(lines, mid...)
	for i := len(al) - suf; i < len(al); i++ {
		lines = append(lines, Line{Op: Equal, Text: al[i]})
	}
	na, nb := 0, 0
	for i := range lines {
		switch lines[i].Op {
		case Equal:
			na++
			nb++
			lines[i].A, lines[i].B = na, nb
		case Delete:
			na++
			lines[i].A = na
		case Insert:
			nb++
			lines[i].B = nb
		}
	}
	return lines, true
}

// Hunks groups lines, keeping context unchanged lines around each change.
func Hunks(lines []Line, context int) []Hunk {
	keep := make([]bool, len(lines))
	for i, l := range lines {
		if l.Op == Equal {
			continue
		}
		for j := max(0, i-context); j <= min(len(lines)-1, i+context); j++ {
			keep[j] = true
		}
	}
	var hunks []Hunk
	var cur []Line
	skipped := 0
	for i, l := range lines {
		if keep[i] {
			if skipped > 0 {
				if cur != nil {
					hunks = append(hunks, Hunk{Lines: cur})
					cur = nil
				}
				hunks = append(hunks, Hunk{Skipped: skipped})
				skipped = 0
			}
			cur = append(cur, l)
		} else {
			skipped++
		}
	}
	if cur != nil {
		hunks = append(hunks, Hunk{Lines: cur})
	}
	if skipped > 0 {
		hunks = append(hunks, Hunk{Skipped: skipped})
	}
	return hunks
}

func split(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func myers(a, b []string) ([]Line, bool) {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil, true
	}
	maxD := min(n+m, maxEdits)
	offset := maxD + 1
	v := make([]int, 2*maxD+3)
	var trace [][]int
	for d := 0; d <= maxD; d++ {
		snapshot := make([]int, len(v))
		copy(snapshot, v)
		trace = append(trace, snapshot)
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
			if x >= n && y >= m {
				return backtrack(a, b, trace, offset, d), true
			}
		}
	}
	return nil, false
}

func backtrack(a, b []string, trace [][]int, offset, d int) []Line {
	x, y := len(a), len(b)
	var out []Line
	for ; d > 0; d-- {
		v := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := v[offset+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			out = append(out, Line{Op: Equal, Text: a[x]})
		}
		if x == prevX {
			y--
			out = append(out, Line{Op: Insert, Text: b[y]})
		} else {
			x--
			out = append(out, Line{Op: Delete, Text: a[x]})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		out = append(out, Line{Op: Equal, Text: a[x]})
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}
