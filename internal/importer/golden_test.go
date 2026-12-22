package importer

import (
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/golden"
	"github.com/yexca/recordtree/internal/store"
	"github.com/yexca/recordtree/internal/workbook/workbooktest"
)

// goldenImports is what the Python importer did with MEGA JSON and with a sequence of workbooks.
type goldenImports struct {
	Parts         map[string]string `json:"parts"` // Parts of every workbook.
	MaskedColumns [][2]string       `json:"masked_columns"`
	FixedValues   []string          `json:"fixed_values"`
	MegaJSON      []struct {
		In    string            `json:"in"`
		Links []domain.LinkItem `json:"links"`
		Error *struct {
			Type     string  `json:"type"`
			Message  string  `json:"message"`
			RawValue *string `json:"raw_value"`
		} `json:"error"`
	} `json:"mega_json"`
	Imports []goldenImport `json:"imports"`
}

type goldenImport struct {
	Name           string            `json:"name"`
	Parts          map[string]string `json:"parts"`
	SQL            []string          `json:"sql"` // Runs before the import.
	golden.Outcome `json:",embed"`
	Events         [][3]any         `json:"events"` // Phase, completed rows, and total rows.
	Tables         []jsontext.Value `json:"tables"` // Each one as its name and rows, after the import.
}

// comparableError returns the message and raw value of a row-level error as far as both
// implementations write the same. The JSON parsers word a syntax error differently, and Python
// stores a rejected JSON object, list, or boolean in the notation of Python instead of JSON.
func comparableError(errorType, message string, rawValue *string) (string, string) {
	raw := "null"
	if rawValue != nil {
		raw = *rawValue
	}
	switch {
	case errorType == "mega_json_parse_error":
		message, _, _ = strings.Cut(message, ":")
	case errorType != "mega_json_invalid_root" && strings.ContainsAny(raw[:min(len(raw), 1)], "{["):
		raw = raw[:1]
	case raw == "True" || raw == "true" || raw == "nan":
		raw = "null"
	}
	return message, raw
}

func TestParseLinksMatchesPython(t *testing.T) {
	for _, c := range golden.Load[goldenImports](t, "imports.json").MegaJSON {
		t.Run(c.In, func(t *testing.T) {
			links, err := parseLinks(domain.Strip(c.In))
			switch {
			case c.Error == nil && err != nil:
				t.Errorf("got %s: %s, want links", err.ErrorType, err)
			case c.Error == nil:
				got, want := mustMarshal(t, links), mustMarshal(t, c.Links)
				if got != want {
					t.Errorf("got  %s\nwant %s", got, want)
				}
			case err == nil:
				t.Errorf("got links, want %s", c.Error.Type)
			default:
				message, raw := comparableError(err.ErrorType, err.Message, err.RawValue)
				wantMessage, wantRaw := comparableError(c.Error.Type, c.Error.Message, c.Error.RawValue)
				if err.ErrorType != c.Error.Type || message != wantMessage || raw != wantRaw {
					t.Errorf("got  %s, %s, %s\nwant %s, %s, %s", err.ErrorType, message, raw, c.Error.Type, wantMessage, wantRaw)
				}
			}
		})
	}
}

func mustMarshal(t testing.TB, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestImportsMatchPython(t *testing.T) {
	want := golden.Load[goldenImports](t, "imports.json")
	checkImports(t, &want, want.Imports)
}

// TestRandomImportsMatchBothImplementations has Python import sequences of random workbooks, and
// repeats them. `make go-parity` sets the variable to a Python command.
func TestRandomImportsMatchBothImplementations(t *testing.T) {
	python := strings.Fields(os.Getenv("RECORDTREE_PYTHON"))
	if len(python) == 0 {
		t.Skip("RECORDTREE_PYTHON is not set")
	}
	path := filepath.Join(t.TempDir(), "random.json")
	script := filepath.Join("..", "..", "scripts", "go_golden.py")
	output, err := exec.CommandContext(t.Context(), python[0], append(python[1:], script, "random-imports", path)...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var random struct {
		Sequences [][]goldenImport `json:"sequences"`
	}
	if err := json.Unmarshal(data, &random); err != nil {
		t.Fatal(err)
	}
	want := golden.Load[goldenImports](t, "imports.json")
	for i, sequence := range random.Sequences {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			checkImports(t, &want, sequence)
		})
	}
}

// checkImports runs a sequence of imports into one database and compares the outcome, the progress
// reports, and every table with Python's after each of them.
func checkImports(t *testing.T, shared *goldenImports, sequence []goldenImport) {
	if len(sequence) == 0 {
		t.Fatal("no imports")
	}
	directory := t.TempDir()
	db := openDatabase(t, filepath.Join(directory, "library.sqlite3"))
	raw, err := sql.Open("sqlite", db.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	execute := func(statement string, arguments ...any) {
		t.Helper()
		if _, err := raw.ExecContext(t.Context(), statement, arguments...); err != nil {
			t.Fatal(err)
		}
	}
	for i, step := range sequence {
		ok := t.Run(step.Name, func(t *testing.T) {
			parts := maps.Clone(shared.Parts)
			maps.Copy(parts, step.Parts)
			path := filepath.Join(directory, fmt.Sprintf("import%d.xlsx", i+1))
			workbooktest.Write(t, path, parts)
			for _, statement := range step.SQL {
				execute(statement)
			}

			var events [][3]any
			settings := config.Config{LogsDir: filepath.Join(directory, "config", "logs")}
			result, err := Import(t.Context(), db, settings, path, Options{
				AllowLargeRemoval: true, // Python has no limit.
				Progress: func(p domain.ImportProgress) {
					events = append(events, [3]any{p.Phase, p.CompletedRows, *p.TotalRows})
				},
			})
			if err == nil {
				result.SourcePath = filepath.Base(result.SourcePath)
				if result.ErrorCSVPath != nil {
					relative, err := filepath.Rel(directory, *result.ErrorCSVPath)
					if err != nil {
						t.Fatal(err)
					}
					result.ErrorCSVPath = new(filepath.ToSlash(relative))
				}
			}
			step.Check(t, result, err)
			if got, want := mustMarshal(t, events), mustMarshal(t, step.Events); got != want {
				t.Errorf("events: got %s\nwant %s", got, want)
			}

			for _, column := range shared.MaskedColumns {
				execute(fmt.Sprintf("UPDATE %s SET %s = ? WHERE %[2]s NOT LIKE 'import %%'", column[0], column[1]), fmt.Sprintf("import %d", i+1))
			}
			for _, statement := range shared.FixedValues {
				execute(statement)
			}
			for _, table := range step.Tables {
				checkTable(t, raw, table)
			}
		})
		if !ok {
			return // Later imports start from a different database.
		}
	}
}

func openDatabase(t testing.TB, path string) *store.DB {
	t.Helper()
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.InitializeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	return db
}

// checkTable compares the rows of a table with its golden form, the name followed by the rows.
func checkTable(t *testing.T, db *sql.DB, golden jsontext.Value) {
	t.Helper()
	var want []any
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	name := want[0].(string)
	rows, err := db.QueryContext(t.Context(), "SELECT * FROM "+name+" ORDER BY 1, 2")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var got []any
	for rows.Next() {
		row, targets := make([]any, len(columns)), make([]any, len(columns))
		for i := range row {
			targets[i] = &row[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if name == "import_errors" {
		for _, row := range slices.Concat(got, want[1:]) {
			row := row.([]any)
			var raw *string
			if text, ok := row[6].(string); ok {
				raw = &text
			}
			row[5], row[6] = comparableError(row[4].(string), row[5].(string), raw)
		}
	}
	if len(got) != len(want)-1 {
		t.Errorf("%s has %d rows, want %d", name, len(got), len(want)-1)
	}
	for i := range min(len(got), len(want)-1) {
		if got, want := mustMarshal(t, got[i]), mustMarshal(t, want[i+1]); got != want {
			t.Errorf("%s: got  %s\n%*s  want %s", name, got, len(name), "", want)
		}
	}
}
