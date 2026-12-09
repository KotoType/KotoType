package session

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/KotoType/KotoType/internal/config"
	"github.com/KotoType/KotoType/internal/desktop"
)

const (
	TypingLive      = ""          // Type hypotheses as they arrive and revise them.
	TypingConfirmed = "confirmed" // Type a sentence only once it is final.

	PunctuationKeep    = ""
	PunctuationNoFinal = "no-final"
	PunctuationNone    = "none"
	PunctuationSpace   = "space"
)

var Typings = []config.Choice{
	{Value: TypingLive, Name: "边说边上屏（会回改）"},
	{Value: TypingConfirmed, Name: "整句确认后上屏"},
}

// Punctuations control how trailing and mid-sentence punctuation is formatted.
var Punctuations = []config.Choice{
	{Value: PunctuationKeep, Name: "智能添加标点"},
	{Value: PunctuationNoFinal, Name: "省略句末标点"},
	{Value: PunctuationNone, Name: "省略所有标点"},
	{Value: PunctuationSpace, Name: "空格代替标点"},
}

// AutoStops are EndPause durations sent to ASR providers.
var AutoStops = []config.Choice{
	{Value: "", Name: "不自动结束（连续听写）"},
	{Value: "1s", Name: "停顿 1 秒后结束"},
	{Value: "1.5s", Name: "停顿 1.5 秒后结束"},
	{Value: "2s", Name: "停顿 2 秒后结束"},
	{Value: "3s", Name: "停顿 3 秒后结束"},
	{Value: "5s", Name: "停顿 5 秒后结束"},
}

const (
	sentenceEnders = "。！？!?"
	otherMarks     = "，、；：,“”‘’《》〈〉（）【】…—"
)

// ApplyReplacements replaces configured keywords in a single non-recursive pass,
// preferring longer matches first so shorter rules never split longer ones.
// Exact literal rules run before homophonic pinyin rules.
func ApplyReplacements(text string, rules []config.ReplaceRule) string {
	if text == "" || len(rules) == 0 {
		return text
	}
	var literal []config.ReplaceRule
	hasPinyin := false
	for _, r := range rules {
		if r.From == "" {
			continue
		}
		if r.Pinyin {
			hasPinyin = true
		} else {
			literal = append(literal, r)
		}
	}
	if len(literal) > 0 {
		sort.SliceStable(literal, func(i, j int) bool {
			return len(literal[i].From) > len(literal[j].From)
		})
		pairs := make([]string, 0, len(literal)*2)
		for _, r := range literal {
			pairs = append(pairs, r.From, r.To)
		}
		text = strings.NewReplacer(pairs...).Replace(text)
	}
	if hasPinyin {
		text = applyPinyinReplacements(text, rules)
	}
	return text
}

// Format applies the punctuation setting and optional keyword replacement rules
// locally on the recognized text. A "." only counts as punctuation at the end
// of a sentence, so decimals and domain names survive.
func Format(text, punctuation string, rules ...config.ReplaceRule) string {
	// English models start their output with a space.
	text = strings.TrimLeft(text, " ")
	if punctuation != PunctuationKeep {
		runes := []rune(text)
		var out strings.Builder
		for i, r := range runes {
			mark := strings.ContainsRune(sentenceEnders, r) ||
				r == '.' && (i == len(runes)-1 || runes[i+1] == ' ') ||
				punctuation != PunctuationNoFinal && strings.ContainsRune(otherMarks, r)
			switch {
			case !mark:
				out.WriteRune(r)
			case punctuation == PunctuationSpace:
				out.WriteRune(' ')
			}
		}
		if punctuation != PunctuationSpace {
			text = out.String()
		} else {
			// "Hello, world." became "Hello  world ": one space per gap, none trailing.
			text = strings.Join(strings.Fields(out.String()), " ")
		}
	}
	return ApplyReplacements(text, rules)
}

// typist keeps the external text field's active composition equal to the
// formatted transcript. In confirmed mode only the stable prefix is composed.
type typist struct {
	target       desktop.Target
	confirmed    bool
	punctuation  string
	replacements []config.ReplaceRule
	composed     string
}

func (t *typist) update(text string, stable int) error {
	if t.confirmed {
		stable = max(0, min(stable, len(text)))
		for stable > 0 && stable < len(text) && !utf8.RuneStart(text[stable]) {
			stable--
		}
		text = text[:stable]
	}
	next := Format(text, t.punctuation, t.replacements...)
	if next == t.composed {
		return nil
	}
	if err := t.target.Compose(next); err != nil {
		return err
	}
	t.composed = next
	return nil
}
