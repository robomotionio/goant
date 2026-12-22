package unicase

import (
	"testing"
	"unicode"
)

// Two characters match case-insensitively exactly when their representatives
// agree, so a representative has to be its own.
func TestCanonIsIdempotent(t *testing.T) {
	for _, c := range []struct {
		name string
		f    Canon
	}{{"Legacy", Legacy}, {"Unicode", Unicode}} {
		covered := map[rune]bool{}
		c.f.AddCanon(0, unicode.MaxRune, func(rune) {})
		for _, cr := range caseRanges {
			for r := cr[0]; r <= cr[1]; r++ {
				covered[r] = true
			}
		}
		for r := rune(0); r <= unicode.MaxRune; r++ {
			x := c.f(r)
			if c.f(x) != x {
				t.Errorf("%s(%04X) = %04X, which maps on to %04X", c.name, r, x, c.f(x))
			}
			if x != r && r >= 0x80 && !covered[r] {
				t.Errorf("%s moves %04X, which caseRanges does not cover", c.name, r)
			}
		}
	}
}

func TestCanon(t *testing.T) {
	for _, c := range []struct {
		a, b            rune
		legacy, unicode bool
	}{
		{'a', 'A', true, true},
		{0xB5, 0x39C, true, true},     // µ Μ
		{0x3BC, 0x39C, true, true},    // μ Μ
		{0x17F, 's', false, true},     // ſ: a non-ASCII letter may not become an ASCII one
		{0x212A, 'k', false, true},    // K
		{0x2126, 0x3C9, false, true},  // Ω, which is already uppercase
		{0xDF, 0x1E9E, false, true},   // ß ẞ
		{0x1F80, 0x1F88, false, true}, // ᾀ ᾈ: the full uppercase is two letters
		{0x390, 0x1FD3, false, true},
		{0x130, 'i', false, false},
		{0x131, 'i', false, false},
		{0x19B, 0xA7DC, true, true}, // Unicode 16
		{0x16EA0, 0x16EBB, true, true},
	} {
		if got := Legacy(c.a) == Legacy(c.b); got != c.legacy {
			t.Errorf("Legacy: %04X matches %04X = %v", c.a, c.b, got)
		}
		if got := Unicode(c.a) == Unicode(c.b); got != c.unicode {
			t.Errorf("Unicode: %04X matches %04X = %v", c.a, c.b, got)
		}
	}
}
