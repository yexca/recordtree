package httpapi

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
)

// maxBody is the largest JSON body in bytes.
const maxBody = 1 << 20

// input reads the parameters of a request and collects what is wrong with them.
type input struct {
	request  *http.Request
	problems []string
	path     parameters
	query    parameters
}

// parameters are the named values of one part of a request. Values from the path and the query are
// JSON strings, so that every part converts them by the same rules.
type parameters struct {
	lookup func(name string) (value jsontext.Value, ok bool)
	report func(problem string)
}

// unknown stands for parameters that cannot be read. Nothing is reported about them, because the
// reason was.
var unknown = parameters{
	report: func(string) {},
	lookup: func(string) (jsontext.Value, bool) { return nil, false },
}

func newInput(r *http.Request) *input {
	in := &input{request: r}
	in.path = parameters{report: in.report, lookup: func(name string) (jsontext.Value, bool) {
		return quote(r.PathValue(name)), true
	}}
	// A semicolon is part of a value, which url.ParseQuery would refuse.
	query, err := url.ParseQuery(strings.ReplaceAll(r.URL.RawQuery, ";", "%3B"))
	if err != nil {
		in.report("The query contains an invalid percent-encoding.")
	}
	in.query = parameters{report: in.report, lookup: func(name string) (jsontext.Value, bool) {
		values := query[name]
		if len(values) == 0 {
			return nil, false
		}
		return quote(values[len(values)-1]), true
	}}
	return in
}

func quote(text string) jsontext.Value {
	quoted, err := jsontext.AppendQuote(nil, strings.ToValidUTF8(text, "\ufffd"))
	if err != nil {
		panic(err) // The text is valid UTF-8.
	}
	return quoted
}

func (in *input) report(problem string) { in.problems = append(in.problems, problem) }

// err returns what is wrong with the parameters that were read, or nil.
func (in *input) err() error {
	if len(in.problems) == 0 {
		return nil
	}
	return &invalidInput{strings.Join(in.problems, " ")}
}

// invalidInput means that a request lacks a parameter or has one of the wrong type.
type invalidInput struct{ message string }

func (e *invalidInput) Error() string { return e.message }

// body reads the members of the JSON object that the request must contain.
func (in *input) body() parameters {
	contentType, _, _ := mime.ParseMediaType(in.request.Header.Get("Content-Type"))
	if contentType != "application/json" && !strings.HasSuffix(contentType, "+json") {
		in.report("The request must contain JSON with the content type application/json.")
		return unknown
	}
	data, err := io.ReadAll(http.MaxBytesReader(nil, in.request.Body, maxBody))
	if err != nil {
		in.report("The request could not be read: " + err.Error() + ".")
		return unknown
	}
	body := jsontext.Value(bytes.TrimPrefix(data, []byte("\ufeff")))
	if !body.IsValid(jsontext.AllowDuplicateNames(true)) {
		in.report("The request does not contain valid JSON.")
		return unknown
	}
	return parseObject("The request body", body, in.report)
}

// object reads the members of a JSON object inside a JSON object.
func (p parameters) object(name string) parameters {
	value, ok := p.lookup(name)
	if !ok {
		p.report(name + " is required.")
		return unknown
	}
	return parseObject(name, value, p.report)
}

func parseObject(name string, value jsontext.Value, report func(string)) parameters {
	var members map[string]jsontext.Value
	if value.Kind() != '{' || json.Unmarshal(value, &members, jsontext.AllowDuplicateNames(true)) != nil {
		report(name + " must be an object.")
		return unknown
	}
	return parameters{report: report, lookup: func(name string) (jsontext.Value, bool) {
		member, ok := members[name]
		return member, ok
	}}
}

// kind is a type of parameter.
type kind[T any] struct {
	convert     func(value jsontext.Value) (T, bool)
	requirement string // Completes the sentence "<name> must be".
}

// required reads a parameter without a default.
func required[T any](p parameters, name string, kind kind[T]) T {
	value, ok := p.lookup(name)
	if !ok {
		p.report(name + " is required.")
		var none T
		return none
	}
	return convert(p, name, value, kind)
}

// withDefault reads a parameter that may be missing.
func withDefault[T any](p parameters, name string, kind kind[T], fallback T) T {
	value, ok := p.lookup(name)
	if !ok {
		return fallback
	}
	return convert(p, name, value, kind)
}

// optional reads a parameter that may be missing or null, which gives nil.
func optional[T any](p parameters, name string, kind kind[T]) *T {
	value, ok := p.lookup(name)
	if !ok || value.Kind() == 'n' {
		return nil
	}
	return new(convert(p, name, value, kind))
}

func convert[T any](p parameters, name string, value jsontext.Value, kind kind[T]) T {
	converted, ok := kind.convert(value)
	if !ok {
		p.report(name + " must be " + kind.requirement + ".")
	}
	return converted
}

// The conversions follow Pydantic, so a client may send a number as text, for example.
var (
	text    = kind[string]{toText, "text"}
	integer = kind[int64]{toInteger, "an integer"}
	boolean = kind[bool]{toBoolean, "true or false"}
	// integers is a list. It is never nil.
	integers = kind[[]int64]{func(value jsontext.Value) ([]int64, bool) { return toList(value, toInteger) }, "a list of integers"}
	// fileTypes is a comma-separated text or a list of texts.
	fileTypes = kind[string]{toFileTypes, "text or a list of texts"}
	// concurrency accepts only a whole number that is written as one.
	concurrency = kind[int64]{toConcurrency, "an integer from 1 to " + strconv.Itoa(config.MaxConcurrentDownloads)}
	jobKind     = kind[string]{toJobKind, `"import" or "download"`}
)

func toText(value jsontext.Value) (string, bool) {
	if value.Kind() != '"' {
		return "", false
	}
	unquoted, err := jsontext.AppendUnquote(nil, value)
	return string(unquoted), err == nil
}

func toInteger(value jsontext.Value) (int64, bool) {
	switch value.Kind() {
	case '"':
		text, _ := toText(value)
		return domain.ParseInteger(text)
	case 't':
		return 1, true
	case 'f':
		return 0, true
	case '0':
		if number, ok := domain.ParseInteger(string(value)); ok {
			return number, true
		}
		number, err := strconv.ParseFloat(string(value), 64)
		if err != nil || number != math.Trunc(number) {
			return 0, false
		}
		return domain.ParseInteger(strconv.FormatFloat(number, 'f', 0, 64))
	default:
		return 0, false
	}
}

func toBoolean(value jsontext.Value) (result, ok bool) {
	switch value.Kind() {
	case 't', 'f':
		return value.Kind() == 't', true
	case '"':
		text, _ := toText(value)
		text = strings.ToLower(text)
		result = slices.Contains([]string{"1", "true", "t", "yes", "y", "on"}, text)
		return result, result || slices.Contains([]string{"0", "false", "f", "no", "n", "off"}, text)
	default:
		number, ok := toInteger(value)
		return number == 1, ok && (number == 0 || number == 1)
	}
}

func toList[T any](value jsontext.Value, convert func(jsontext.Value) (T, bool)) ([]T, bool) {
	var items []jsontext.Value
	if value.Kind() != '[' || json.Unmarshal(value, &items, jsontext.AllowDuplicateNames(true)) != nil {
		return nil, false
	}
	list := make([]T, len(items))
	for i, item := range items {
		var ok bool
		if list[i], ok = convert(item); !ok {
			return nil, false
		}
	}
	return list, true
}

func toFileTypes(value jsontext.Value) (string, bool) {
	if value.Kind() == '"' {
		return toText(value)
	}
	types, ok := toList(value, toText)
	return strings.Join(types, ","), ok
}

func toConcurrency(value jsontext.Value) (int64, bool) {
	number, err := strconv.ParseInt(string(value), 10, 64)
	return number, err == nil && config.ValidateMaxConcurrentDownloads(number) == nil
}

func toJobKind(value jsontext.Value) (string, bool) {
	text, _ := toText(value)
	return text, text == "import" || text == "download"
}
