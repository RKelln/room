// Package words mints team codes from the EFF long word list (7,776 words,
// about 12.9 bits each).
package words

import (
	"crypto/rand"
	_ "embed"
	"math/big"
	"strings"
)

//go:embed eff_large_wordlist.txt
var raw string

var list = func() []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			out = append(out, f[1])
		}
	}
	return out
}()

// Code returns n random words joined with hyphens.
func Code(n int) string {
	w := make([]string, n)
	max := big.NewInt(int64(len(list)))
	for i := range w {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic(err)
		}
		w[i] = list[k.Int64()]
	}
	return strings.Join(w, "-")
}

// Known reports whether w is on the list.
func Known(w string) bool { return known[w] }

var known = func() map[string]bool {
	m := make(map[string]bool, len(list))
	for _, w := range list {
		m[w] = true
		for _, part := range strings.Split(w, "-") { // "yo-yo" is typed and split as two
			m[part] = true
		}
	}
	return m
}()

// Closest returns the list word one slip away from w (a letter added, dropped,
// changed, or two swapped), or "" if there is none or more than one.
func Closest(w string) string {
	found := ""
	for _, c := range list {
		if oneSlip(w, c) {
			if found != "" {
				return ""
			}
			found = c
		}
	}
	return found
}

func oneSlip(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 || a == b {
		return false
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if len(a) < len(b) {
		return a[i:] == b[i+1:]
	}
	if a[i+1:] == b[i+1:] {
		return true
	}
	return i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] && a[i+2:] == b[i+2:]
}
