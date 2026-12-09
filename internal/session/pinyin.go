package session

import (
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/mozillazg/go-pinyin"

	"github.com/KotoType/KotoType/internal/config"
)

var (
	pinyinArgs = func() pinyin.Args {
		a := pinyin.NewArgs()
		a.Style = pinyin.Normal
		a.Heteronym = true
		return a
	}()

	syllableSetOnce sync.Once
	validSyllables  map[string]bool
)

func initValidSyllables() {
	syllableSetOnce.Do(func() {
		validSyllables = make(map[string]bool, 450)
		for cp := range pinyin.PinyinDict {
			for _, s := range pinyin.SinglePinyin(rune(cp), pinyinArgs) {
				if s != "" {
					validSyllables[s] = true
				}
			}
		}
	})
}

func uniqueStrings(in []string) []string {
	if len(in) <= 1 {
		return in
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		dup := false
		for _, prev := range out {
			if prev == s {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, s)
		}
	}
	return out
}

// splitConnectedPinyin segments a continuous ASCII pinyin string such as
// "sidimu" into the fewest valid Mandarin syllables (["si", "di", "mu"]).
func splitConnectedPinyin(s string) []string {
	initValidSyllables()
	n := len(s)
	if n == 0 {
		return nil
	}
	// dp[i] = minimum syllables to cover s[:i]; -1 means unreachable.
	dp := make([]int, n+1)
	prev := make([]int, n+1)
	for i := 1; i <= n; i++ {
		dp[i] = -1
	}
	for i := 0; i < n; i++ {
		if dp[i] < 0 {
			continue
		}
		for l := 1; l <= 6 && i+l <= n; l++ {
			if validSyllables[s[i:i+l]] {
				if dp[i+l] < 0 || dp[i]+1 < dp[i+l] {
					dp[i+l] = dp[i] + 1
					prev[i+l] = i
				}
			}
		}
	}
	if dp[n] < 0 {
		return nil
	}
	var rev []string
	for cur := n; cur > 0; cur = prev[cur] {
		rev = append(rev, s[prev[cur]:cur])
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

type pinyinPattern struct {
	syllables [][]string // Per-character allowed normalized syllables.
	to        string
}

// parsePinyinPattern turns either Chinese characters ("斯蒂姆"), space-separated
// pinyin ("si di mu"), or connected pinyin ("sidimu") into syllable slots.
func parsePinyinPattern(from string) [][]string {
	from = strings.TrimSpace(from)
	if from == "" {
		return nil
	}
	var hasHan bool
	for _, r := range from {
		if unicode.Is(unicode.Han, r) {
			hasHan = true
			break
		}
	}
	if hasHan {
		var out [][]string
		for _, r := range from {
			if unicode.IsSpace(r) {
				continue
			}
			py := uniqueStrings(pinyin.SinglePinyin(r, pinyinArgs))
			if len(py) == 0 {
				return nil
			}
			out = append(out, py)
		}
		return out
	}

	// Pure ASCII pinyin: split on whitespace/apostrophes/hyphens first,
	// then segment any connected chunks like "sidimu".
	fields := strings.FieldsFunc(strings.ToLower(from), func(r rune) bool {
		return unicode.IsSpace(r) || r == '\'' || r == '-'
	})
	var out [][]string
	for _, f := range fields {
		parts := splitConnectedPinyin(f)
		if len(parts) == 0 {
			out = append(out, []string{f})
			continue
		}
		for _, p := range parts {
			out = append(out, []string{p})
		}
	}
	return out
}

func syllablesIntersect(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}

// applyPinyinReplacements performs a single left-to-right non-recursive pass
// replacing consecutive Han runs whose pinyin syllables match a rule.
func applyPinyinReplacements(text string, rules []config.ReplaceRule) string {
	var patterns []pinyinPattern
	for _, r := range rules {
		if !r.Pinyin || r.From == "" {
			continue
		}
		if sy := parsePinyinPattern(r.From); len(sy) > 0 {
			patterns = append(patterns, pinyinPattern{syllables: sy, to: r.To})
		}
	}
	if len(patterns) == 0 {
		return text
	}
	// Longer syllable sequences match first.
	sort.SliceStable(patterns, func(i, j int) bool {
		return len(patterns[i].syllables) > len(patterns[j].syllables)
	})

	runes := []rune(text)
	runePy := make([][]string, len(runes))
	hasAnyHan := false
	for i, r := range runes {
		if unicode.Is(unicode.Han, r) {
			if py := uniqueStrings(pinyin.SinglePinyin(r, pinyinArgs)); len(py) > 0 {
				runePy[i] = py
				hasAnyHan = true
			}
		}
	}
	if !hasAnyHan {
		return text
	}

	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(runes); {
		if len(runePy[i]) == 0 {
			out.WriteRune(runes[i])
			i++
			continue
		}
		matched := false
		for _, p := range patterns {
			k := len(p.syllables)
			if i+k > len(runes) {
				continue
			}
			ok := true
			for j := 0; j < k; j++ {
				if len(runePy[i+j]) == 0 || !syllablesIntersect(runePy[i+j], p.syllables[j]) {
					ok = false
					break
				}
			}
			if ok {
				out.WriteString(p.to)
				i += k
				matched = true
				break
			}
		}
		if !matched {
			out.WriteRune(runes[i])
			i++
		}
	}
	return out.String()
}
