package httpapi

import (
	"encoding/json/jsontext"
	"testing"
)

// A client may write a value in more than one way.
func TestValuesAreConverted(t *testing.T) {
	const refused = -999
	for value, want := range map[string]int64{
		`"7"`: 7, `7`: 7, `7.0`: 7, `1e1`: 10, `"-1"`: -1, `"+2"`: 2, `" 2 "`: 2, `"2.0"`: 2, `"1_0"`: 10, `true`: 1, `false`: 0,
		`"2.5"`: refused, `2.5`: refused, `"1e1"`: refused, `"x"`: refused, `""`: refused, `null`: refused, `[1]`: refused, `{}`: refused,
	} {
		got, ok := toInteger(jsontext.Value(value))
		if want == refused && ok || want != refused && (!ok || got != want) {
			t.Errorf("integer %s: got %d, %t", value, got, ok)
		}
	}
	for _, list := range []struct {
		values   []string
		want, ok bool
	}{
		{[]string{`true`, `1`, `1.0`, `"1"`, `"TRUE"`, `"t"`, `"Yes"`, `"y"`, `"on"`}, true, true},
		{[]string{`false`, `0`, `"0"`, `"False"`, `"f"`, `"No"`, `"n"`, `"off"`}, false, true},
		{[]string{`2`, `-1`, `"2"`, `""`, `" true"`, `"x"`, `null`, `[]`}, false, false},
	} {
		for _, value := range list.values {
			if got, ok := toBoolean(jsontext.Value(value)); ok != list.ok || ok && got != list.want {
				t.Errorf("boolean %s: got %t, %t", value, got, ok)
			}
		}
	}
	links, ok := toList(jsontext.Value(`["3", 1.0, true]`), toInteger)
	equal(t, "list", []any{links, ok}, []any{[]int64{3, 1, 1}, true})
	types, ok := toFileTypes(jsontext.Value(`["mp4", ".M4A"]`))
	equal(t, "file types", []any{types, ok}, []any{"mp4,.M4A", true})
}
