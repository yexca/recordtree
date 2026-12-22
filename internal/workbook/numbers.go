package workbook

import (
	"encoding/xml"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// numberStyle is how a style shows a number.
type numberStyle int

const (
	plainNumber  numberStyle = iota
	dateNumber               // Days since the epoch.
	durationDate             // Days that count as a duration, such as "[h]:mm".
)

// readStyles reads which cell styles mark dates.
func (s *Sheet) readStyles(d *xml.Decoder) error {
	var sheet struct {
		Formats []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		Styles []struct {
			FormatID int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if err := d.Decode(&sheet); err != nil {
		return err
	}
	codes := map[int]string{}
	for _, format := range sheet.Formats {
		codes[format.ID] = format.Code
	}
	for _, style := range sheet.Styles {
		code, custom := codes[style.FormatID]
		if !custom {
			code = builtinDateFormats[style.FormatID]
		}
		s.styles = append(s.styles, formatStyle(code))
	}
	return nil
}

// builtinDateFormats holds the predefined formats for dates and times that openpyxl knows. A file
// refers to them without repeating their code.
var builtinDateFormats = map[int]string{
	14: "mm-dd-yy", 15: "d-mmm-yy", 16: "d-mmm", 17: "mmm-yy", 18: "h:mm AM/PM", 19: "h:mm:ss AM/PM", 20: "h:mm", 21: "h:mm:ss",
	22: "m/d/yy h:mm", 45: "mm:ss", 46: "[h]:mm:ss", 47: "mmss.0",
}

var (
	// formatLiteral matches the parts of a format that are not placeholders: quoted text and
	// brackets such as colors and locales, but also elapsed time such as [h].
	formatLiteral = regexp.MustCompile(`".*?"|\[[^\]]*\]`)
	elapsedPart   = regexp.MustCompile(`^\[(?:hh?|mm?|ss?)\]$`)
	elapsedTime   = regexp.MustCompile(`(?i)\[(?:hh?|mm?|ss?)\]`)
	datePart      = regexp.MustCompile(`(?:^|[^_\\])[dmhysDMHYS]`)
)

// formatStyle classifies a number format by its first section, the one for positive numbers.
func formatStyle(code string) numberStyle {
	code, _, _ = strings.Cut(code, ";")
	placeholders := formatLiteral.ReplaceAllStringFunc(code, func(literal string) string {
		if elapsedPart.MatchString(literal) {
			return literal
		}
		return ""
	})
	switch {
	case !datePart.MatchString(placeholders):
		return plainNumber
	case elapsedTime.MatchString(code):
		return durationDate
	default:
		return dateNumber
	}
}

const (
	dayMilliseconds = 24 * 60 * 60 * 1000
	// maxDays is more than the days between any two dates of years 1 to 9999.
	maxDays = 4_000_000
	// invalidDate is what a date cell shows whose number is no date.
	invalidDate = Error("#VALUE!")
)

// styled returns the value of a number cell with a style: a date when the style shows dates.
func (s *Sheet) styled(number any, styleID string) any {
	id := 0
	if styleID != "" {
		var err error
		if id, err = strconv.Atoi(styleID); err != nil {
			return number
		}
	}
	if id < 0 || id >= len(s.styles) || s.styles[id] == plainNumber {
		return number
	}
	var days float64
	switch number := number.(type) {
	case int64:
		days = float64(number)
	case float64:
		days = number
	default:
		return invalidDate // An integer that does not fit.
	}
	if !(math.Abs(days) < maxDays) { // Also false for NaN.
		return invalidDate
	}
	if s.styles[id] == durationDate {
		return durationText(days)
	}
	return dateValue(days, s.epoch)
}

// dateValue converts days since the epoch to a date, or below one day to the text of a clock time.
func dateValue(days float64, epoch time.Time) any {
	day := math.Floor(days)
	milliseconds := math.RoundToEven((days - day) * (24 * 60 * 60) * 1000)
	clock := time.Duration(milliseconds) * time.Millisecond
	if day == 0 && milliseconds < dayMilliseconds {
		return clockText(clock)
	}
	if days > 0 && days < 60 && epoch.Year() < 1900 {
		day++ // Excel counts a February 29 in 1900.
	}
	date := epoch.AddDate(0, 0, int(day)).Add(clock)
	if date.Year() < 1 || date.Year() > 9999 {
		return invalidDate
	}
	return date
}

func clockText(clock time.Duration) string {
	return time.Time{}.Add(clock).Format("15:04:05") + fractionText(clock)
}

func fractionText(clock time.Duration) string {
	if microseconds := clock % time.Second / time.Microsecond; microseconds != 0 {
		return fmt.Sprintf(".%06d", microseconds)
	}
	return ""
}

// durationText writes a duration like Python's timedelta: "2 days, 1:02:03".
func durationText(days float64) string {
	day := math.Floor(days)
	microseconds := math.RoundToEven((days - day) * (24 * 60 * 60) * 1e6)
	clock := time.Duration(math.RoundToEven(microseconds/1000)) * time.Millisecond
	day += float64(clock / (24 * time.Hour))
	clock %= 24 * time.Hour
	text := fmt.Sprintf("%d:%02d:%02d", clock/time.Hour, clock/time.Minute%60, clock/time.Second%60) + fractionText(clock)
	switch day {
	case 0:
		return text
	case 1, -1:
		return fmt.Sprintf("%d day, %s", int(day), text)
	default:
		return fmt.Sprintf("%d days, %s", int(day), text)
	}
}

var isoDatePattern = regexp.MustCompile(
	`^(?:([0-9]{4})-([0-9]{2})-([0-9]{2}))?T?(?:([0-9]{2}):([0-9]{2})(?::([0-9]{2})(\.[0-9]{1,3})?)?)?`)

// parseISODate reads the text of a cell that stores a date as ISO 8601.
func parseISODate(text string) (any, error) {
	parts := isoDatePattern.FindStringSubmatch(text)
	hasDate, hasTime := parts[1] != "", parts[4] != ""
	number := func(i int) int {
		value, _ := strconv.Atoi(parts[i]) // Digits, or empty for 0.
		return value
	}
	fraction, _ := strconv.ParseFloat("0"+parts[7], 64)
	clock := time.Duration(number(4))*time.Hour + time.Duration(number(5))*time.Minute +
		time.Duration(number(6))*time.Second + time.Duration(fraction*1e6)*time.Microsecond
	if !hasDate && !hasTime || number(4) > 23 || number(5) > 59 || number(6) > 59 {
		return nil, fmt.Errorf("invalid date %q", text)
	}
	if !hasDate {
		return clockText(clock), nil
	}
	date := time.Date(number(1), time.Month(number(2)), number(3), 0, 0, 0, 0, time.UTC)
	if number(1) < 1 || int(date.Month()) != number(2) || date.Day() != number(3) {
		return nil, fmt.Errorf("invalid date %q", text)
	}
	return date.Add(clock), nil
}
