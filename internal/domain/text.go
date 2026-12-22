package domain

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// spaceClass is a regexp character class of the code points IsSpace accepts. Go's \s matches
// only ASCII whitespace.
const spaceClass = `[\x{9}-\x{d}\x{1c}-\x{20}\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`

// IsSpace reports whether r is whitespace that Strip removes. Unlike unicode.IsSpace it accepts the
// separators U+001C to U+001F.
func IsSpace(r rune) bool {
	return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f
}

// Strip removes leading and trailing whitespace.
func Strip(text string) string {
	return strings.TrimFunc(text, IsSpace)
}

// CaseFold folds text so that its comparison ignores letter case. The table is fixed because source keys are
// hashes of folded text, so a newer Unicode version must not change them.
func CaseFold(text string) string {
	var folded strings.Builder
	folded.Grow(len(text))
	for _, r := range text {
		if r < utf8.RuneSelf {
			if 'A' <= r && r <= 'Z' {
				r += 'a' - 'A'
			}
			folded.WriteByte(byte(r))
		} else if replacement, ok := caseFoldTable[r]; ok {
			folded.WriteString(replacement)
		} else {
			folded.WriteRune(r)
		}
	}
	return folded.String()
}

var integerPattern = regexp.MustCompile(`^([+-]?[0-9]+(?:_[0-9]+)*)(?:\.0+)?$`)

// ParseInteger reads a whole number that the user typed. Surrounding whitespace, underscores
// between digits, and decimals of zero are allowed. A number beyond 64 bits is the closest one
// that fits, so it stays out of range for every limit and id.
func ParseInteger(text string) (int64, bool) {
	parts := integerPattern.FindStringSubmatch(Strip(text))
	if parts == nil {
		return 0, false
	}
	number, _ := strconv.ParseInt(strings.ReplaceAll(parts[1], "_", ""), 10, 64) // Fails only when it does not fit.
	return number, true
}

// CleanText returns the stripped text of a workbook cell or JSON value, or nil when the value is
// nil, NaN, or blank. Source keys and stored values depend on how it writes
// numbers, booleans ("True"), and times ("2026-01-02 00:00:00").
func CleanText(value any) *string {
	if number, ok := value.(float64); ok && math.IsNaN(number) {
		return nil
	}
	if text := Strip(textOf(value)); text != "" {
		return &text
	}
	return nil
}

// NormalizeSearchText returns the form that names are stored in and searched by.
func NormalizeSearchText(text string) string {
	return CaseFold(Strip(text))
}

// NormalizeFileType returns the extension of a file name, the text after its last dot, in lower
// case and with a leading dot, or nil for a name without one.
func NormalizeFileType(fileName string) *string {
	dot := strings.LastIndexByte(fileName, '.')
	if dot < 0 {
		return nil
	}
	extension := NormalizeSearchText(fileName[dot+1:])
	if extension == "" {
		return nil
	}
	return new("." + extension)
}

// textOf writes a value for CleanText.
func textOf(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return value
	case bool:
		if value {
			return "True"
		}
		return "False"
	case float64:
		return floatText(value)
	case time.Time:
		if value.Nanosecond() >= int(time.Microsecond) {
			return value.Format("2006-01-02 15:04:05.000000")
		}
		return value.Format(time.DateTime)
	default:
		return fmt.Sprint(value)
	}
}

func floatText(value float64) string {
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return strings.ToLower(strings.TrimPrefix(strconv.FormatFloat(value, 'g', -1, 64), "+"))
	}
	if size := math.Abs(value); size != 0 && (size < 1e-4 || size >= 1e16) {
		return strconv.FormatFloat(value, 'e', -1, 64)
	}
	text := strconv.FormatFloat(value, 'f', -1, 64)
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text
}
