package domain

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	monthPattern = `(1[0-2]|0[1-9]|[1-9])`
	dayPattern   = `(3[01]|[12][0-9]|0[1-9]|[1-9]| [1-9])`
)

// datePatterns match a year, month, and day, and the clock time that may follow. Slashes and dots
// between the parts are replaced with hyphens before matching.
var datePatterns = []*regexp.Regexp{
	regexp.MustCompile(`^([0-9]{4})-` + monthPattern + `-` + dayPattern +
		`(?:` + spaceClass + `+(?:2[0-3]|[01][0-9]|[0-9]):[0-5]?[0-9](?::[0-5]?[0-9])?)?$`),
	regexp.MustCompile(`^([0-9]{4})年` + monthPattern + `月` + dayPattern + `日$`),
}

var dateSeparators = strings.NewReplacer("/", "-", ".", "-")

// NormalizeDate returns the date of a workbook cell or of user input as YYYY-MM-DD, or nil when
// the value is nil, NaN, or blank. It accepts times, the forms "2026-1-2", "2026/1/2", "2026.1.2",
// and "2026年1月2日", the first three with an optional clock time, and the ISO 8601 forms that
// Python's datetime.fromisoformat accepts. Anything else is a ValidationError.
//
// Excel serial dates are not guessed: a number counts as its digits, so 20260102 is a date.
func NormalizeDate(value any) (*string, error) {
	switch typed := value.(type) {
	case time.Time:
		date := typed.Format(time.DateOnly)
		return &date, nil
	case float64:
		if typed == math.Trunc(typed) && !math.IsInf(typed, 0) {
			value = strconv.FormatFloat(typed+0, 'f', 0, 64) // Adding 0 drops the sign of -0.
		}
	}
	text := CleanText(value)
	if text == nil {
		return nil, nil
	}
	date, ok := parseDateText(*text)
	if !ok {
		return nil, &ValidationError{Message: "Invalid date value: " + *text}
	}
	normalized := date.Format(time.DateOnly)
	return &normalized, nil
}

func parseDateText(text string) (time.Time, bool) {
	normalized := dateSeparators.Replace(text)
	for _, pattern := range datePatterns {
		parts := pattern.FindStringSubmatch(normalized)
		if parts == nil {
			continue
		}
		year, _ := strconv.Atoi(parts[1])
		month, _ := strconv.Atoi(parts[2])
		day, _ := strconv.Atoi(strings.TrimSpace(parts[3]))
		if date, ok := calendarDate(year, month, day); ok {
			return date, true
		}
	}
	return parseISODate(text)
}

// calendarDate returns the date when it exists in years 1 to 9999.
func calendarDate(year, month, day int) (time.Time, bool) {
	date := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	return date, year >= 1 && date.Year() == year && int(date.Month()) == month && date.Day() == day
}

// parseISODate returns the date of an ISO 8601 text. It accepts exactly what
// datetime.fromisoformat accepts in Python 3.12: calendar and week dates in basic and extended
// form, then any single separator character and a clock time with an optional UTC offset.
func parseISODate(text string) (time.Time, bool) {
	if len(text) < 7 {
		return time.Time{}, false
	}
	length := isoDateLength(text)
	if length < 0 {
		return time.Time{}, false
	}
	date, ok := parseISODatePart(text, length)
	if !ok {
		return time.Time{}, false
	}
	if len(text) == length {
		return date, true
	}
	_, separator := utf8.DecodeRuneInString(text[length:])
	return date, validISOTime(text[length+separator:])
}

// isoDateLength returns the length of the date that starts text, or -1. The separator may be any
// character, even a digit or a hyphen, so the forms are told apart by their fifth and sixth
// characters and, for week dates, by what follows.
func isoDateLength(text string) int {
	if len(text) == 7 {
		return 7
	}
	switch {
	case text[4] == '-' && text[5] == 'W':
		switch {
		case len(text) == 8 || text[8] != '-':
			return 8 // YYYY-Www
		case len(text) == 9:
			return -1
		case len(text) > 10 && isDigit(text[10]):
			return 8 // YYYY-Www-HH, with a hyphen as the separator
		default:
			return 10 // YYYY-Www-D
		}
	case text[4] == '-':
		return 10 // YYYY-MM-DD
	case text[4] == 'W':
		end := 7
		for end < len(text) && isDigit(text[end]) {
			end++
		}
		if end < 9 {
			return end // YYYYWww or YYYYWwwD
		}
		if end%2 == 0 {
			return 7
		}
		return 8
	default:
		return 8 // YYYYMMDD
	}
}

func parseISODatePart(text string, length int) (time.Time, bool) {
	scanner := digitScanner{text: text}
	year := scanner.digits(4)
	extended := scanner.accept('-')
	if scanner.accept('W') {
		week := scanner.digits(2)
		day := 1
		if scanner.pos < length {
			if extended {
				scanner.expect('-')
			}
			day = scanner.digits(1)
		}
		if scanner.failed {
			return time.Time{}, false
		}
		return weekDate(year, week, day)
	}
	month := scanner.digits(2)
	if extended {
		scanner.expect('-')
	}
	day := scanner.digits(2)
	if scanner.failed {
		return time.Time{}, false
	}
	return calendarDate(year, month, day)
}

// weekDate returns the date of an ISO week and weekday, where Monday is 1.
func weekDate(year, week, day int) (time.Time, bool) {
	if year < 1 || day < 1 || day > 7 {
		return time.Time{}, false
	}
	january4 := time.Date(year, time.January, 4, 0, 0, 0, 0, time.UTC) // Always in week 1.
	monday := january4.AddDate(0, 0, -int(january4.Weekday()+6)%7)
	date := monday.AddDate(0, 0, (week-1)*7+day-1)
	actualYear, actualWeek := date.ISOWeek()
	return date, actualYear == year && actualWeek == week && date.Year() <= 9999
}

// validISOTime checks HH[:MM[:SS]], with an optional fraction and an optional Z or UTC offset.
func validISOTime(text string) bool {
	zone := strings.IndexAny(text, "+-Z")
	if zone < 0 {
		clock, ok := parseISOClock(text, false)
		return ok && clock.valid()
	}
	clock, ok := parseISOClock(text[:zone], true)
	if !ok || !clock.valid() {
		return false
	}
	if text[zone] == 'Z' {
		return zone == len(text)-1
	}
	offset, ok := parseISOClock(text[zone+1:], false)
	return ok && offset.hour*3600+offset.minute*60+offset.second < 24*3600
}

type isoClock struct{ hour, minute, second int }

func (c isoClock) valid() bool { return c.hour < 24 && c.minute < 60 && c.second < 60 }

// parseISOClock reads the clock time that is all of text. Like CPython, it ignores one stray
// character before a zone, and lets a colon, or nothing in the basic form, start the fraction.
func parseISOClock(text string, zoneFollows bool) (isoClock, bool) {
	var clock isoClock
	scanner := digitScanner{text: text}
	extended := false
	for i, part := range []*int{&clock.hour, &clock.minute, &clock.second} {
		if i == 1 {
			extended = scanner.peek() == ':'
		}
		if i > 0 && extended {
			scanner.expect(':')
		}
		*part = scanner.digits(2)
		switch len(text) - scanner.pos {
		case 0:
			return clock, !scanner.failed
		case 1:
			return clock, !scanner.failed && zoneFollows
		}
		if scanner.accept('.') || scanner.accept(',') || i == 2 && (!extended || scanner.accept(':')) {
			for !scanner.done() && !scanner.failed {
				scanner.digits(1)
			}
			return clock, !scanner.failed
		}
	}
	return clock, false
}

// digitScanner reads fixed-width numbers. The first mismatch sets failed.
type digitScanner struct {
	text   string
	pos    int
	failed bool
}

func (s *digitScanner) done() bool { return s.pos >= len(s.text) }

// peek returns the next byte, or 0 at the end.
func (s *digitScanner) peek() byte {
	if s.done() {
		return 0
	}
	return s.text[s.pos]
}

func (s *digitScanner) accept(char byte) bool {
	if s.done() || s.text[s.pos] != char {
		return false
	}
	s.pos++
	return true
}

func (s *digitScanner) expect(char byte) {
	if !s.accept(char) {
		s.failed = true
	}
}

func (s *digitScanner) digits(count int) int {
	number := 0
	for range count {
		if s.done() || !isDigit(s.text[s.pos]) {
			s.failed = true
			return 0
		}
		number = number*10 + int(s.text[s.pos]-'0')
		s.pos++
	}
	return number
}

func isDigit(char byte) bool { return '0' <= char && char <= '9' }
