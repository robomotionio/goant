package engine

import (
	"math"
	"strings"
	"time"
)

// Date.parse. The Date Time String Format is the specification's and is matched
// exactly; everything else is implementation-defined, and what is accepted there
// is what the browsers agree on.

// parseDate returns the time value a string denotes, or NaN.
func parseDate(s string) float64 {
	if f, ok := parseISODate(s); ok {
		return timeClip(f.timeValue())
	}
	// A string in the shape of the ISO format — a hyphenated date with a T after
	// it — is not given a second chance under looser rules.
	if i := strings.IndexAny(s, "Tt"); i > 0 && strings.Trim(s[:i], "+-0123456789") == "" {
		return math.NaN()
	}
	if f, ok := parseLegacyDate(s); ok {
		return timeClip(f.timeValue())
	}
	return math.NaN()
}

// dateFields is a date as it was written: a wall clock, and what it is relative
// to.
type dateFields struct {
	year, month, day int // month is 1-based
	h, m, s          int
	ns               int
	local            bool // no offset was given and local time is meant
	offset           int  // seconds east of UTC, when not local
}

func (f dateFields) timeValue() float64 {
	if f.local {
		return float64(time.Date(f.year, time.Month(f.month), f.day, f.h, f.m, f.s, f.ns, localLoc()).UnixMilli())
	}
	return float64(time.Date(f.year, time.Month(f.month), f.day, f.h, f.m, f.s-f.offset, f.ns, time.UTC).UnixMilli())
}

func daysInMonth(year, month int) int {
	return time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// parseISODate matches the Date Time String Format (21.4.1.32): YYYY, YYYY-MM or
// YYYY-MM-DD, with an expanded ±YYYYYY year, and optionally THH:mm, THH:mm:ss or
// THH:mm:ss.sss with an offset. A date alone is UTC and a date with a time is
// local, which is the specification's rule and not an oversight.
func parseISODate(s string) (dateFields, bool) {
	f := dateFields{month: 1, day: 1}
	bad := dateFields{}
	// digits reads exactly n digits.
	digits := func(n int) (int, bool) {
		if len(s) < n {
			return 0, false
		}
		v := 0
		for i := 0; i < n; i++ {
			if s[i] < '0' || s[i] > '9' {
				return 0, false
			}
			v = v*10 + int(s[i]-'0')
		}
		s = s[n:]
		return v, true
	}
	lit := func(c byte) bool {
		if s == "" || s[0] != c {
			return false
		}
		s = s[1:]
		return true
	}
	var ok bool
	if neg := lit('-'); neg || lit('+') {
		if f.year, ok = digits(6); !ok || neg && f.year == 0 {
			return bad, false
		}
		if neg {
			f.year = -f.year
		}
	} else if f.year, ok = digits(4); !ok {
		return bad, false
	}
	if lit('-') {
		if f.month, ok = digits(2); !ok || f.month < 1 || f.month > 12 {
			return bad, false
		}
		if lit('-') {
			if f.day, ok = digits(2); !ok || f.day < 1 || f.day > daysInMonth(f.year, f.month) {
				return bad, false
			}
		}
	}
	if s == "" {
		return f, true
	}
	if !lit('T') {
		return bad, false
	}
	if f.h, ok = digits(2); !ok || f.h > 24 || !lit(':') {
		return bad, false
	}
	if f.m, ok = digits(2); !ok || f.m > 59 {
		return bad, false
	}
	if lit(':') {
		if f.s, ok = digits(2); !ok || f.s > 59 {
			return bad, false
		}
		if lit('.') {
			if f.ns, ok = fraction(&s); !ok {
				return bad, false
			}
		}
	}
	// 24:00:00 is midnight at the end of the day, and nothing after it is.
	if f.h == 24 && (f.m != 0 || f.s != 0 || f.ns != 0) {
		return bad, false
	}
	switch {
	case s == "":
		f.local = true
	case s == "Z":
	case s[0] == '+' || s[0] == '-':
		sign := 1
		if s[0] == '-' {
			sign = -1
		}
		s = s[1:]
		oh, ok1 := digits(2)
		colon := lit(':')
		om, ok2 := digits(2)
		if !ok1 || !colon || !ok2 || oh > 23 || om > 59 || s != "" {
			return bad, false
		}
		f.offset = sign * (oh*3600 + om*60)
	default:
		return bad, false
	}
	return f, true
}

// fraction reads the digits of a fractional second as nanoseconds.
func fraction(s *string) (int, bool) {
	ns, scale, n := 0, 100_000_000, 0
	for ; n < len(*s) && (*s)[n] >= '0' && (*s)[n] <= '9'; n++ {
		ns += int((*s)[n]-'0') * scale
		scale /= 10
	}
	*s = (*s)[n:]
	return ns, n > 0
}

var monthPrefixes = [12]string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}

// legacyZones are the zone names RFC 822 mail headers use, in hours.
var legacyZones = map[string]int{"z": 0, "ut": 0, "utc": 0, "gmt": 0,
	"est": -5, "edt": -4, "cst": -6, "cdt": -5, "mst": -7, "mdt": -6, "pst": -8, "pdt": -7}

// parseLegacyDate reads a date the way browsers do when it is not in the ISO
// format: a handful of numbers and words in almost any order. What Date's own
// toString and toUTCString print has to come back through here, and so does
// "3/14/2026", "14 March 2026 3:05 pm" and "2026-3-14 15:05:01".
func parseLegacyDate(s string) (dateFields, bool) {
	f := dateFields{local: true}
	bad := dateFields{}
	type number struct{ v, digits int }
	var nums []number
	haveTime, haveZone := false, false
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '(': // a comment, such as the zone's name in toString's output
			depth := 0
			for ; i < len(s); i++ {
				if s[i] == '(' {
					depth++
				} else if s[i] == ')' {
					if depth--; depth == 0 {
						i++
						break
					}
				}
			}
		case c >= '0' && c <= '9':
			n := number{}
			for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
				if n.v = n.v*10 + int(s[i]-'0'); n.v > 99_999_999 {
					return bad, false
				}
				n.digits++
			}
			if i >= len(s) || s[i] != ':' {
				nums = append(nums, n)
				continue
			}
			// A time: h:mm, h:mm:ss or h:mm:ss.sss.
			if haveTime {
				return bad, false
			}
			haveTime = true
			f.h = n.v
			part := func() (int, bool) {
				i++ // the colon
				v, start := 0, i
				for ; i < len(s) && s[i] >= '0' && s[i] <= '9' && i-start < 3; i++ {
					v = v*10 + int(s[i]-'0')
				}
				return v, i > start && v <= 59
			}
			var ok bool
			if f.m, ok = part(); !ok {
				return bad, false
			}
			if i < len(s) && s[i] == ':' {
				if f.s, ok = part(); !ok {
					return bad, false
				}
				if i < len(s) && s[i] == '.' {
					rest := s[i+1:]
					if f.ns, ok = fraction(&rest); !ok {
						return bad, false
					}
					i = len(s) - len(rest)
				}
			}
		case (c == '+' || c == '-') && (haveTime || haveZone):
			// An offset, which only means something once there is a time (or a GMT)
			// for it to follow: ±h, ±hh, ±hhmm or ±hh:mm.
			sign := 1
			if c == '-' {
				sign = -1
			}
			i++
			v, start := 0, i
			for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
				v = v*10 + int(s[i]-'0')
			}
			hh, mm := v, 0
			switch n := i - start; {
			case n == 0 || n > 4:
				return bad, false
			case n > 2:
				hh, mm = v/100, v%100
			case i < len(s) && s[i] == ':':
				i++
				start = i
				for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
					mm = mm*10 + int(s[i]-'0')
				}
				if i-start != 2 {
					return bad, false
				}
			}
			if hh > 23 || mm > 59 {
				return bad, false
			}
			haveZone, f.local = true, false
			f.offset = sign * (hh*3600 + mm*60)
		case c == '+' && len(nums) == 0:
			i++ // the sign of an expanded year
		case c|0x20 >= 'a' && c|0x20 <= 'z':
			start := i
			for i < len(s) && s[i]|0x20 >= 'a' && s[i]|0x20 <= 'z' {
				i++
			}
			if !legacyWord(&f, strings.ToLower(s[start:i]), &haveZone, haveTime) {
				return bad, false
			}
		case c == ' ' || c == ',' || c == '/' || c == '-' || c == '.' || c == '\t' || c == '\n':
			i++
		default:
			return bad, false
		}
	}
	if f.h > 24 || f.h == 24 && (f.m != 0 || f.s != 0 || f.ns != 0) {
		return bad, false
	}

	// Which number is which. With the month named there are a day and a year in
	// either order, and the first that could be the day is; without it the order
	// is m/d/y, or y/m/d when the first cannot be a month.
	day := func(n number) bool { return n.v >= 1 && n.v <= 31 }
	var year number
	switch {
	case f.month > 0 && len(nums) == 1 && !day(nums[0]):
		f.day, year = 1, nums[0]
	case f.month > 0 && len(nums) == 2 && day(nums[0]):
		f.day, year = nums[0].v, nums[1]
	case f.month > 0 && len(nums) == 2 && day(nums[1]):
		f.day, year = nums[1].v, nums[0]
	case f.month == 0 && len(nums) == 3 && nums[0].v > 31:
		year, f.month, f.day = nums[0], nums[1].v, nums[2].v
	case f.month == 0 && len(nums) == 3:
		f.month, f.day, year = nums[0].v, nums[1].v, nums[2]
	default:
		return bad, false
	}
	if f.month < 1 || f.month > 12 || f.day < 1 || f.day > 31 {
		return bad, false
	}
	f.year = year.v
	if year.digits <= 2 { // the century is a guess, and this is everybody's
		if f.year < 50 {
			f.year += 2000
		} else {
			f.year += 1900
		}
	}
	return f, true
}

// legacyWord takes one word of a legacy date: a month, a weekday, am or pm, or a
// zone.
func legacyWord(f *dateFields, w string, haveZone *bool, haveTime bool) bool {
	if off, ok := legacyZones[w]; ok {
		*haveZone, f.local, f.offset = true, false, off*3600
		return true
	}
	if w == "am" || w == "pm" {
		if !haveTime || f.h < 1 || f.h > 12 {
			return false
		}
		f.h %= 12
		if w == "pm" {
			f.h += 12
		}
		return true
	}
	if len(w) < 3 {
		return false
	}
	for i, p := range monthPrefixes {
		if strings.HasPrefix(w, p) {
			if f.month != 0 {
				return false
			}
			f.month = i + 1
			return true
		}
	}
	switch w[:3] {
	case "sun", "mon", "tue", "wed", "thu", "fri", "sat":
		return true // whatever it says, the date is what counts
	}
	return false
}
