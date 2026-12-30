package archive

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

type DiffLine struct {
	Op   string `json:"op"` // " ", "+", "-", "…"
	Text string `json:"text"`
}

func IsText(b []byte) bool { return utf8.Valid(b) && bytes.IndexByte(b, 0) < 0 }

func lines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// Diff compares two texts line by line. ok is false when they are too large.
func Diff(a, b []byte) (out []DiffLine, ok bool) {
	x, y := lines(a), lines(b)
	pre := 0
	for pre < len(x) && pre < len(y) && x[pre] == y[pre] {
		pre++
	}
	suf := 0
	for suf < len(x)-pre && suf < len(y)-pre && x[len(x)-1-suf] == y[len(y)-1-suf] {
		suf++
	}
	mx, my := x[pre:len(x)-suf], y[pre:len(y)-suf]
	if len(mx)*len(my) > 9_000_000 {
		return nil, false
	}
	w := len(my) + 1
	l := make([]int32, (len(mx)+1)*w)
	for i := len(mx) - 1; i >= 0; i-- {
		for j := len(my) - 1; j >= 0; j-- {
			if mx[i] == my[j] {
				l[i*w+j] = l[(i+1)*w+j+1] + 1
			} else {
				l[i*w+j] = max(l[(i+1)*w+j], l[i*w+j+1])
			}
		}
	}
	var all []DiffLine
	for _, s := range x[:pre] {
		all = append(all, DiffLine{" ", s})
	}
	i, j := 0, 0
	for i < len(mx) || j < len(my) {
		switch {
		case i < len(mx) && j < len(my) && mx[i] == my[j]:
			all = append(all, DiffLine{" ", mx[i]})
			i++
			j++
		case i < len(mx) && (j == len(my) || l[(i+1)*w+j] >= l[i*w+j+1]):
			all = append(all, DiffLine{"-", mx[i]})
			i++
		default:
			all = append(all, DiffLine{"+", my[j]})
			j++
		}
	}
	for _, s := range x[len(x)-suf:] {
		all = append(all, DiffLine{" ", s})
	}
	// Keep three lines of context around each change.
	keep := make([]bool, len(all))
	for k, d := range all {
		if d.Op != " " {
			for c := max(0, k-3); c <= min(len(all)-1, k+3); c++ {
				keep[c] = true
			}
		}
	}
	gap := false
	for k, d := range all {
		if keep[k] {
			out = append(out, d)
			gap = false
		} else if !gap {
			out = append(out, DiffLine{"…", ""})
			gap = true
		}
	}
	return out, true
}
