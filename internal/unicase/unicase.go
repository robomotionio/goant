// Package unicase holds the simple case mappings and case foldings ECMAScript
// is defined over, at the Unicode version the rest of the engine uses.
//
// Go's unicode package is at 15.0 and the property tables in internal/regexpjs
// are at 17.0, so the letters that gained case in between are listed here. The
// list was computed by comparing the unicode package with UnicodeData.txt and
// CaseFolding.txt from the 17.0.0 UCD over every code point; when Go's tables
// catch up it becomes redundant and nothing else changes.
package unicase

import "unicode"

// added are the uppercase/lowercase pairs Unicode 16 and 17 introduced, as runs:
// upper..upper+n-1 pair with lower..lower+n-1.
var added = []struct{ upper, lower, n rune }{
	{0x1C89, 0x1C8A, 1},
	{0xA7CB, 0x0264, 1},
	{0xA7CC, 0xA7CD, 1},
	{0xA7CE, 0xA7CF, 1},
	{0xA7D2, 0xA7D3, 1},
	{0xA7D4, 0xA7D5, 1},
	{0xA7DA, 0xA7DB, 1},
	{0xA7DC, 0x019B, 1},
	{0x10D50, 0x10D70, 0x16}, // Garay
	{0x16EA0, 0x16EBB, 0x19}, // Beria Erfe
}

// ToUpper is the simple uppercase mapping.
func ToUpper(r rune) rune {
	if r < 0x80 {
		if 'a' <= r && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	if u := unicode.ToUpper(r); u != r {
		return u
	}
	for _, p := range added {
		if d := r - p.lower; d >= 0 && d < p.n {
			return p.upper + d
		}
	}
	return r
}

// ToLower is the simple lowercase mapping.
func ToLower(r rune) rune {
	if r < 0x80 {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}
	if l := unicode.ToLower(r); l != r {
		return l
	}
	for _, p := range added {
		if d := r - p.upper; d >= 0 && d < p.n {
			return p.lower + d
		}
	}
	return r
}

// PatchUpper and PatchLower apply the mappings above that golang.org/x/text,
// which is at the same version as Go, leaves alone. They return s itself when
// there is nothing to do.
func PatchUpper(s string) string { return patch(s, false) }
func PatchLower(s string) string { return patch(s, true) }

func patch(s string, lower bool) string {
	var out []rune
	i := 0
	for _, r := range s {
		m := r
		if r >= 0x0264 || r == 0x019B {
			for _, p := range added {
				from, to := p.lower, p.upper
				if lower {
					from, to = to, from
				}
				if d := r - from; d >= 0 && d < p.n {
					m = to + d
					break
				}
			}
		}
		if m != r && out == nil {
			out = []rune(s)
		}
		if out != nil {
			out[i] = m
		}
		i++
	}
	if out == nil {
		return s
	}
	return string(out)
}

// Canon answers one representative for each set of characters that match each
// other case-insensitively, so that ch matches p exactly when their
// representatives are equal. It is Canonicalize (22.2.2.7.3) up to the choice of
// representative, which for an ASCII letter is the lowercase one.
type Canon func(rune) rune

// Legacy is Canonicalize for a pattern with neither `u` nor `v`: the uppercase
// mapping, unless that is more than one character, or would take a character
// from outside ASCII into it.
func Legacy(r rune) rune {
	if r < 0x80 {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}
	if multiUpper(r) {
		return r
	}
	if u := ToUpper(r); u >= 0x80 {
		return u
	}
	return r
}

// multiUpper reports whether r has a simple uppercase mapping that its full one
// disagrees with by being longer: the Greek letters with ypogegrammeni, whose
// SpecialCasing uppercase is two letters. (The other characters with a long
// uppercase, ß and the ligatures, have no simple one to be tempted by.)
func multiUpper(r rune) bool {
	return r >= 0x1F80 && r <= 0x1FF3 &&
		(r <= 0x1FAF || r == 0x1FB3 || r == 0x1FC3 || r == 0x1FF3)
}

// Unicode is Canonicalize for a `u` or `v` pattern: simple case folding.
func Unicode(r rune) rune {
	if r < 0x80 {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}
	switch r {
	case 0x017F: // ſ
		return 's'
	case 0x212A: // K
		return 'k'
	// Pairs CaseFolding.txt folds together that are not each other's upper or
	// lower case, so no case mapping connects them.
	case 0x1FD3:
		return 0x0390
	case 0x1FE3:
		return 0x03B0
	case 0xFB06:
		return 0xFB05
	}
	// The least member of the simple-fold orbit.
	least := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		least = min(least, f)
	}
	if least == r {
		for _, p := range added {
			if d := r - p.upper; d >= 0 && d < p.n {
				return min(r, p.lower+d)
			}
			if d := r - p.lower; d >= 0 && d < p.n {
				return min(r, p.upper+d)
			}
		}
	}
	return least
}

// caseRanges covers every non-ASCII character that either Canon moves, and
// little else, so that a range over most of Unicode need not be walked.
var caseRanges = [][2]rune{{0x80, 0x24FF}, {0x2C00, 0x2DFF}, {0xA640, 0xA69F}, {0xA720, 0xABFF},
	{0xFB00, 0xFB06}, {0xFF20, 0xFF5F}, {0x10400, 0x105FF}, {0x10C80, 0x10DFF}, {0x118A0, 0x118FF},
	{0x16E40, 0x16EDF}, {0x1E900, 0x1E95F}}

// AddCanon calls add with the representative of every character of lo..hi that
// is not its own.
func (c Canon) AddCanon(lo, hi rune, add func(rune)) {
	for r := max(lo, 'A'); r <= min(hi, 'Z'); r++ {
		add(c(r))
	}
	for _, cr := range caseRanges {
		for r := max(lo, cr[0]); r <= min(hi, cr[1]); r++ {
			if x := c(r); x != r {
				add(x)
			}
		}
	}
}
