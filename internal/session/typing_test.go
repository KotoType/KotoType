package session

import (
	"image"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/KotoType/KotoType/internal/config"
)

func TestFormat(t *testing.T) {
	const chinese = "早上好，今天的日程安排是什么？帮我订一张票。"
	const chineseMarks = "他说：“《三体》和〈示例〉（注释）【重点】‘引号’……很好——真的！”"
	const english = " Good morning. It costs 3.5 dollars, right?"
	for _, c := range []struct{ text, punctuation, want string }{
		{chinese, PunctuationKeep, chinese},
		{chinese, PunctuationNoFinal, "早上好，今天的日程安排是什么帮我订一张票"},
		{chinese, PunctuationNone, "早上好今天的日程安排是什么帮我订一张票"},
		{chinese, PunctuationSpace, "早上好 今天的日程安排是什么 帮我订一张票"},
		{chineseMarks, PunctuationKeep, chineseMarks},
		{chineseMarks, PunctuationNoFinal, "他说：“《三体》和〈示例〉（注释）【重点】‘引号’……很好——真的”"},
		{chineseMarks, PunctuationNone, "他说三体和示例注释重点引号很好真的"},
		{chineseMarks, PunctuationSpace, "他说 三体 和 示例 注释 重点 引号 很好 真的"},
		{english, PunctuationKeep, "Good morning. It costs 3.5 dollars, right?"},
		{english, PunctuationNoFinal, "Good morning It costs 3.5 dollars, right"},
		{english, PunctuationNone, "Good morning It costs 3.5 dollars right"},
		{english, PunctuationSpace, "Good morning It costs 3.5 dollars right"},
	} {
		if got := Format(c.text, c.punctuation); got != c.want {
			t.Errorf("Format(%q, %q) = %q, want %q", c.text, c.punctuation, got, c.want)
		}
	}
}

func TestApplyReplacements(t *testing.T) {
	rules := []config.ReplaceRule{
		{From: "", To: "ignored"},
		{From: "人工智能", To: "AI"},
		{From: "人工", To: "手工"},
		{From: "克劳德", To: "Claude"},
		{From: "口头禅", To: ""},
	}
	got := Format("人工智能和人工，还有克劳德口头禅。", PunctuationNoFinal, rules...)
	want := "AI和手工，还有Claude"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestApplyReplacementsPinyin(t *testing.T) {
	rules := []config.ReplaceRule{
		{From: "sidimu", To: "Steam", Pinyin: true},
		{From: "克劳德", To: "Claude", Pinyin: true},
		{From: "gei te ha bu", To: "GitHub", Pinyin: true},
		{From: "先", To: "XIAN", Pinyin: true},
	}
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"打开斯蒂姆玩游戏", "打开Steam玩游戏"},
		{"斯迪姆和司地木都是它", "Steam和Steam都是它"}, // includes polyphone 地 (di/de)
		{"我用可老德写代码", "我用Claude写代码"},
		{"提交到给特哈布上", "提交到GitHub上"},
		// Syllable boundary safety: 西安 (xi an) must NOT match 先 (xian).
		{"我去西安旅游", "我去西安旅游"},
	} {
		if got := ApplyReplacements(tc.in, rules); got != tc.want {
			t.Errorf("ApplyReplacements(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// field is an editable text field that tracks every composition update.
type field struct {
	text    string
	revises int
}

func (f *field) Compose(text string) error {
	if !strings.HasPrefix(text, f.text) {
		f.revises++
	}
	f.text = text
	return nil
}
func (f *field) Anchor() (image.Rectangle, bool) { return image.Rectangle{}, false }
func (f *field) Done() <-chan struct{}           { return nil }
func (f *field) Reason() string                  { return "" }
func (f *field) Release()                        {}

// A trace of what the service really sends: hypotheses, then the sentence
// revised with punctuation and marked final.
var trace = []struct {
	text   string
	stable int
}{
	{"早", 0},
	{"早上好今天", 0},
	{"早上好，今天的日程安排是什么", len("早上好，今天的日程安排是什么")},
	{"早上好，今天的日程安排是什么帮我", len("早上好，今天的日程安排是什么")},
	{"早上好，今天的日程安排是什么？帮我订票", len("早上好，今天的日程安排是什么？帮我订票")},
	{"早上好，今天的日程安排是什么？帮我订票。", len("早上好，今天的日程安排是什么？帮我订票。")},
}

func TestLiveTypingRevisesTheField(t *testing.T) {
	var f field
	writer := typist{target: &f}
	for _, u := range trace {
		if err := writer.update(u.text, u.stable); err != nil {
			t.Fatal(err)
		}
		if f.text != u.text {
			t.Fatalf("field holds %q after %q", f.text, u.text)
		}
	}
	if f.revises == 0 {
		t.Fatal("inserting the comma and question mark must have revised earlier text")
	}
}

func TestConfirmedTypingNeverRevises(t *testing.T) {
	for _, punctuation := range []string{PunctuationKeep, PunctuationNoFinal, PunctuationNone, PunctuationSpace} {
		var f field
		writer := typist{target: &f, confirmed: true, punctuation: punctuation}
		for _, u := range trace {
			if err := writer.update(u.text, u.stable); err != nil {
				t.Fatal(err)
			}
			if want := Format(u.text[:u.stable], punctuation); f.text != want {
				t.Fatalf("%q: field holds %q, want %q", punctuation, f.text, want)
			}
		}
		if f.revises != 0 {
			t.Errorf("%q: revised confirmed text %d times", punctuation, f.revises)
		}
	}
}

func TestStableBoundsAndUTF8Safety(t *testing.T) {
	for _, tc := range []struct {
		name   string
		text   string
		stable int
		want   string
	}{
		{"negative", "你好", -5, ""},
		{"overflow", "你好", 999, "你好"},
		{"mid-rune-1", "你好世界", 1, ""},
		{"mid-rune-2", "你好世界", 2, ""},
		{"mid-rune-4", "你好世界", 4, "你"},
		{"exact-rune", "你好世界", 6, "你好"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f field
			writer := typist{target: &f, confirmed: true}
			if err := writer.update(tc.text, tc.stable); err != nil {
				t.Fatal(err)
			}
			if !utf8.ValidString(f.text) {
				t.Fatalf("invalid UTF-8 produced: %q", f.text)
			}
			if f.text != tc.want {
				t.Fatalf("got %q, want %q", f.text, tc.want)
			}
		})
	}
}
