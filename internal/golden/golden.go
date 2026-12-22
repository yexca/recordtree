// Package golden compares results with those that scripts/go_golden.py recorded from the Python
// code. Only tests use it.
package golden

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Path returns the path of a file in the repository's testdata directory. It holds for tests of
// packages directly below internal, which run in their package directory.
func Path(name string) string {
	return filepath.Join("..", "..", "testdata", name)
}

// Load decodes a testdata file into T.
func Load[T any](t testing.TB, name string) T {
	t.Helper()
	data, err := os.ReadFile(Path(name))
	if err != nil {
		t.Fatal(err)
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	return value
}

// Outcome is what a Python call returned or raised.
type Outcome struct {
	Result jsontext.Value `json:"result"`
	Error  *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// Check reports a difference between the outcome and what the Go code returned.
func (o Outcome) Check(t testing.TB, result any, err error) {
	t.Helper()
	if o.Error != nil {
		if err == nil {
			t.Errorf("got no error, want %s: %s", o.Error.Type, o.Error.Message)
			return
		}
		if name := typeName(err); name != o.Error.Type || err.Error() != o.Error.Message {
			t.Errorf("got %s: %s\nwant %s: %s", name, err, o.Error.Type, o.Error.Message)
		}
		return
	}
	if err != nil {
		t.Errorf("got error %q, want %s", err, o.Result)
		return
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Error(err)
		return
	}
	got, want := jsontext.Value(data), o.Result.Clone()
	if err := got.Canonicalize(jsontext.CanonicalizeRawInts(false)); err != nil {
		t.Error(err)
	}
	if err := want.Canonicalize(jsontext.CanonicalizeRawInts(false)); err != nil {
		t.Error(err)
	}
	if string(got) != string(want) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// typeName returns the name of an error type without its package, as Python names it.
func typeName(err error) string {
	name := fmt.Sprintf("%T", err)
	return name[strings.LastIndexByte(name, '.')+1:]
}

// Case is one recorded call with a single input.
type Case[T any] struct {
	In      T `json:"in"`
	Outcome `json:",embed"`
}

// Run calls function for every case.
func Run[In, Out any](t *testing.T, name string, cases []Case[In], function func(In) (Out, error)) {
	t.Run(name, func(t *testing.T) {
		if len(cases) == 0 {
			t.Fatal("no cases")
		}
		for _, c := range cases {
			input, err := json.Marshal(c.In)
			if err != nil {
				t.Fatal(err)
			}
			t.Run(string(input), func(t *testing.T) {
				result, err := function(c.In)
				c.Check(t, result, err)
			})
		}
	})
}
