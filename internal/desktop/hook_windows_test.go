package desktop

import "testing"

func TestParseHotkey(t *testing.T) {
	for value, want := range map[string]uint32{
		"":               chordCtrl | chordAlt | 0x20,
		"ctrl+alt+space": chordCtrl | chordAlt | 0x20,
		"Win+Alt+H":      chordWin | chordAlt | 'H',
		"ctrl+shift+f12": chordCtrl | chordShift | 0x7b,
		"f9":             0x78,
		"alt+1":          chordAlt | '1',
	} {
		if got, ok := parseHotkey(value); !ok || got != want {
			t.Errorf("parseHotkey(%q) = %#x, %v; want %#x", value, got, ok, want)
		}
	}
	for _, value := range []string{"ctrl+alt", "ctrl+a+b", "f25", "ctrl+enter"} {
		if got, ok := parseHotkey(value); ok {
			t.Errorf("parseHotkey(%q) = %#x, want failure", value, got)
		}
	}
}

func TestChordMatchingAndModifiers(t *testing.T) {
	c, ok := parseHotkey("ctrl+alt+space")
	if !ok {
		t.Fatal("parseHotkey failed")
	}
	if !isChordModifier(vkCtrl, c) || !isChordModifier(vkAlt, c) {
		t.Fatal("ctrl and alt must be recognized as chord modifiers")
	}
	if isChordModifier(vkShift, c) || isChordModifier(vkLWin, c) || isChordModifier('A', c) {
		t.Fatal("non-chord keys must not be treated as chord modifiers")
	}

	var pressed [256]bool
	pressed[vkCtrl] = true
	pressed[vkAlt] = true
	if !matchesChord(0x20, c, &pressed) {
		t.Fatal("expected ctrl+alt+space to match")
	}
	pressed[vkShift] = true
	if matchesChord(0x20, c, &pressed) {
		t.Fatal("extra shift modifier must not match ctrl+alt+space")
	}

	f9, _ := parseHotkey("f9")
	var empty [256]bool
	if !matchesChord(0x78, f9, &empty) {
		t.Fatal("expected bare F9 to match")
	}
	if isChordModifier(vkCtrl, f9) {
		t.Fatal("ctrl is not a modifier of bare F9")
	}
}
