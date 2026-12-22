package workbook

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/golden"
	"github.com/yexca/recordtree/internal/workbook/workbooktest"
)

// goldenWorkbooks holds workbooks and what openpyxl reads from them.
type goldenWorkbooks struct {
	Parts map[string]string `json:"parts"` // Where a case does not replace them.
	Cases []struct {
		Name    string            `json:"name"`
		Parts   map[string]string `json:"parts"`
		LastRow int64             `json:"last_row"`
		Rows    jsontext.Value    `json:"rows"` // Each row is its number and its cells.
		Fails   bool              `json:"fails"`
	} `json:"cases"`
}

func TestReaderMatchesOpenpyxl(t *testing.T) {
	want := golden.Load[goldenWorkbooks](t, "workbook.json")
	for _, c := range want.Cases {
		t.Run(c.Name, func(t *testing.T) {
			parts := maps.Clone(want.Parts)
			maps.Copy(parts, c.Parts)
			path := filepath.Join(t.TempDir(), "test.xlsx")
			workbooktest.Write(t, path, parts)
			lastRow, rows, err := readAll(path)
			if c.Fails {
				if err == nil {
					t.Errorf("got rows %v, want an error", rows)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if lastRow != c.LastRow {
				t.Errorf("last row = %d, want %d", lastRow, c.LastRow)
			}
			typed := [][]any{}
			for _, row := range rows {
				if cells := typedCells(row.Cells); len(cells) > 0 {
					typed = append(typed, append([]any{row.Number}, cells...))
				}
			}
			golden.Outcome{Result: c.Rows}.Check(t, typed, nil)
		})
	}
}

// readAll returns the rows of a workbook with their own cells.
func readAll(path string) (lastRow int64, rows []Row, err error) {
	sheet, err := Open(path)
	if err != nil {
		return 0, nil, err
	}
	defer sheet.Close()
	for row, err := range sheet.Rows() {
		if err != nil {
			return 0, nil, err
		}
		rows = append(rows, Row{row.Number, append([]any(nil), row.Cells...)})
	}
	return sheet.LastRow(), rows, nil
}

// typedCells writes cells with their types, as the golden file does, without trailing empty ones.
func typedCells(cells []any) []any {
	typed := make([]any, len(cells))
	end := 0
	for i, cell := range cells {
		if cell == nil {
			continue
		}
		end = i + 1
		kind, text := "", ""
		switch cell := cell.(type) {
		case string:
			kind, text = "str", cell
		case Error:
			kind, text = "str", string(cell)
		case int64:
			kind, text = "int", strconv.FormatInt(cell, 10)
		case float64:
			kind, text = "float", *domain.CleanText(cell)
		case bool:
			kind, text = "bool", strconv.FormatBool(cell)
		case time.Time:
			kind, text = "datetime", cell.Format("2006-01-02T15:04:05")
			if cell.Nanosecond() != 0 {
				text += cell.Format(".000000")
			}
		default:
			kind = fmt.Sprintf("%T", cell)
		}
		typed[i] = map[string]string{kind: text}
	}
	return typed[:end]
}

func TestErrorCellsHaveTheirOwnType(t *testing.T) {
	want := golden.Load[goldenWorkbooks](t, "workbook.json")
	path := filepath.Join(t.TempDir(), "test.xlsx")
	parts := want.Parts
	parts["xl/worksheets/sheet1.xml"] = `<worksheet><sheetData><row><c t="e"><v>#N/A</v></c><c s="1"><v>-1E9</v></c></row></sheetData></worksheet>`
	workbooktest.Write(t, path, parts)
	_, rows, err := readAll(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rows[0].Cells, []any{Error("#N/A"), Error("#VALUE!")}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestDamagedFilesAreErrors(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "test.xlsx")
	workbooktest.WriteRows(t, path, []any{"header"}, []any{strings.Repeat("text", 1000)})
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	flipped := bytes.Clone(valid)
	// The checksum follows the data of a part, after a fixed signature. The sheet is the last part.
	flipped[bytes.LastIndex(flipped, []byte("PK\x07\x08"))+4] ^= 1
	for name, data := range map[string][]byte{
		"empty": nil, "not a zip file": []byte("text"), "cut": valid[:len(valid)-30], "wrong checksum": flipped,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "damaged.xlsx")
			if err := os.WriteFile(path, data, 0o666); err != nil {
				t.Fatal(err)
			}
			if _, rows, err := readAll(path); err == nil {
				t.Errorf("got %d rows, want an error", len(rows))
			}
		})
	}
	if _, _, err := readAll(filepath.Join(directory, "missing.xlsx")); err == nil {
		t.Error("got no error for a missing file")
	}
	for _, missing := range []string{"_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels"} {
		parts := golden.Load[goldenWorkbooks](t, "workbook.json").Parts
		delete(parts, missing)
		workbooktest.Write(t, path, parts)
		if _, _, err := readAll(path); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("without %s: got error %v", missing, err)
		}
	}
}

func TestRowsCanStopEarly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.xlsx")
	workbooktest.WriteRows(t, path, []any{1}, []any{2}, []any{3})
	sheet, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sheet.Close()
	for row := range sheet.Rows() {
		if row.Number == 2 {
			return
		}
	}
	t.Error("row 2 is missing")
}
