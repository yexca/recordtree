package importer

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/yexca/recordtree/internal/domain"
)

// lenientJSON accepts what the exporting side may write beyond strict JSON. The last of several
// equal names wins, and half of a surrogate pair becomes a replacement character.
var lenientJSON = json.JoinOptions(jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))

// parseLinks reads the MEGA links of a row from its JSON text. The first problem is the only one
// it reports.
func parseLinks(text string) ([]domain.LinkItem, *domain.ImportRowError) {
	root, err := parseJSON(text)
	if err != nil {
		return nil, rowError("mega_json_parse_error", "MEGA JSON could not be parsed: "+err.Error(), &text)
	}
	if root.Kind() != '{' {
		return nil, rowError("mega_json_invalid_root", "MEGA JSON root must be an object.", &text)
	}
	// The export uses the name MEGALinks for both the list and the URL inside each item.
	var object struct {
		Links jsontext.Value `json:"MEGALinks"`
	}
	mustDecode(root, &object)
	if object.Links.Kind() != '[' {
		return nil, rowError("mega_links_invalid", "MEGALinks must be a list.", &text)
	}
	var items []jsontext.Value
	mustDecode(object.Links, &items)
	links := make([]domain.LinkItem, len(items))
	for i, item := range items {
		link, err := parseLink(item)
		if err != nil {
			return nil, err
		}
		link.LinkOrder = int64(i) + 1
		links[i] = link
	}
	return links, nil
}

func parseLink(item jsontext.Value) (domain.LinkItem, *domain.ImportRowError) {
	if item.Kind() != '{' {
		return domain.LinkItem{}, rowError("mega_links_invalid", "Each MEGALinks item must be an object.", jsonText(item))
	}
	var object struct {
		URL      jsontext.Value `json:"MEGALinks"`
		Size     jsontext.Value `json:"Size"`
		FileName jsontext.Value `json:"FileNames"`
	}
	mustDecode(item, &object)
	url := cleanJSONText(object.URL)
	if url == nil {
		return domain.LinkItem{}, rowError("mega_link_missing", "MEGA link is missing.", jsonText(item))
	}
	size, ok := parseSize(object.Size)
	if !ok {
		return domain.LinkItem{}, rowError("mega_size_invalid", "MEGA size must be an integer.", jsonText(object.Size))
	}
	if size < 0 {
		return domain.LinkItem{}, rowError("mega_size_invalid", "MEGA size must be non-negative.", new(strconv.FormatInt(size, 10)))
	}
	link := domain.LinkItem{MegaURL: *url, SizeBytes: size, FileName: cleanJSONText(object.FileName)}
	if link.FileName != nil {
		link.FileType = domain.NormalizeFileType(*link.FileName)
	}
	return link, nil
}

// nonFinite matches the numbers NaN and Infinity, which JSON does not have but Python and
// JavaScript tools can write, and strings, so that text inside of them is left alone.
var nonFinite = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|\bNaN\b|-?\bInfinity\b`)

// parseJSON returns the only value in text. NaN and Infinity count as null.
func parseJSON(text string) (jsontext.Value, error) {
	var value jsontext.Value
	err := json.Unmarshal([]byte(text), &value, lenientJSON)
	if err == nil {
		return value, nil
	}
	replaced := nonFinite.ReplaceAllStringFunc(text, func(match string) string {
		if match[0] == '"' {
			return match
		}
		return "null"
	})
	if json.Unmarshal([]byte(replaced), &value, lenientJSON) == nil {
		return value, nil
	}
	if syntax, ok := errors.AsType[*jsontext.SyntacticError](err); ok {
		err = fmt.Errorf("%w at byte %d", syntax.Err, syntax.ByteOffset)
	}
	return nil, err
}

// mustDecode decodes a value that is known to be valid and of the kind of target.
func mustDecode(value jsontext.Value, target any) {
	if err := json.Unmarshal(value, target, lenientJSON); err != nil {
		panic(err)
	}
}

// jsonText returns the content of a JSON string and the source text of another value, or nil for
// null and a missing value.
func jsonText(value jsontext.Value) *string {
	switch value.Kind() {
	case jsontext.KindInvalid, 'n':
		return nil
	case '"':
		var text string
		mustDecode(value, &text)
		return &text
	default:
		return new(string(value))
	}
}

func cleanJSONText(value jsontext.Value) *string {
	text := jsonText(value)
	if text == nil {
		return nil
	}
	return domain.CleanText(*text)
}

// parseSize reads a size as Python's int does: a number loses its fraction, and a string holds
// decimal digits of any script with an optional sign and single underscores between them.
func parseSize(value jsontext.Value) (int64, bool) {
	switch value.Kind() {
	case '0':
		text := string(value)
		if !strings.ContainsAny(text, ".eE") {
			size, err := strconv.ParseInt(text, 10, 64)
			return size, err == nil
		}
		size, err := strconv.ParseFloat(text, 64)
		if err != nil || math.Abs(size) >= math.MaxInt64 {
			return 0, false
		}
		return int64(size), true
	case '"':
		return parseIntText(*jsonText(value))
	default:
		return 0, false
	}
}

func parseIntText(text string) (int64, bool) {
	var number strings.Builder
	underscore := true // Not allowed before the first digit.
	for i, r := range domain.Strip(text) {
		switch {
		case r == '_' && !underscore:
			underscore = true
		case i == 0 && (r == '-' || r == '+'):
			number.WriteRune(r)
		case unicode.IsDigit(r):
			number.WriteByte('0' + digitValue(r))
			underscore = false
		default:
			return 0, false
		}
	}
	size, err := strconv.ParseInt(number.String(), 10, 64)
	return size, err == nil && !underscore
}

// digitValue returns the value of a decimal digit. Unicode keeps the ten digits of a script in a
// row, and only complete rows follow one another.
func digitValue(digit rune) byte {
	first := digit
	for unicode.IsDigit(first - 1) {
		first--
	}
	return byte((digit - first) % 10)
}
