// Package workbooktest writes small workbooks for tests and scripts/seed-demo.
package workbooktest

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

const (
	mainNamespace   = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	officeNamespace = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	relationships   = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="` + officeNamespace + `/%s" Target="%s"/></Relationships>`
	contentTypes = `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
		`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`
)

// WriteRows creates a workbook with one sheet. A cell is a string, an integer, a boolean, or nil
// for an empty cell. Text is stored in the cells, as the Record Tree export stores it.
func WriteRows(t testing.TB, path string, rows ...[]any) {
	t.Helper()
	columns := 1
	for _, row := range rows {
		columns = max(columns, len(row))
	}
	WriteRowsDeclaring(t, path, fmt.Sprintf("A1:%c%d", 'A'+columns-1, max(len(rows), 1)), rows...)
}

// WriteRowsDeclaring is WriteRows for a sheet that declares the given size, right or wrong.
func WriteRowsDeclaring(t testing.TB, path, dimension string, rows ...[]any) {
	t.Helper()
	var sheet strings.Builder
	for i, row := range rows {
		fmt.Fprintf(&sheet, `<row r="%d">`, i+1)
		for column, value := range row {
			reference := fmt.Sprintf("%c%d", 'A'+column, i+1)
			switch value := value.(type) {
			case nil:
			case string:
				fmt.Fprintf(&sheet, `<c r="%s" t="inlineStr"><is><t>`, reference)
				if err := xml.EscapeText(&sheet, []byte(value)); err != nil {
					t.Fatal(err)
				}
				sheet.WriteString(`</t></is></c>`)
			case int:
				fmt.Fprintf(&sheet, `<c r="%s"><v>%d</v></c>`, reference, value)
			case bool:
				number := 0
				if value {
					number = 1
				}
				fmt.Fprintf(&sheet, `<c r="%s" t="b"><v>%d</v></c>`, reference, number)
			default:
				t.Fatalf("cell %s has the unsupported type %T", reference, value)
			}
		}
		sheet.WriteString("</row>")
	}
	Write(t, path, map[string]string{
		"[Content_Types].xml": contentTypes, // Python needs it.
		"_rels/.rels":         fmt.Sprintf(relationships, "officeDocument", "xl/workbook.xml"),
		"xl/workbook.xml": `<workbook xmlns="` + mainNamespace + `" xmlns:r="` + officeNamespace +
			`"><sheets><sheet name="Data" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": fmt.Sprintf(relationships, "worksheet", "worksheets/sheet1.xml"),
		"xl/worksheets/sheet1.xml": fmt.Sprintf(`<worksheet xmlns="%s"><dimension ref="%s"/><sheetData>%s</sheetData></worksheet>`,
			mainNamespace, dimension, &sheet),
	})
}

// Write creates a workbook from the texts of its XML parts, by their names in the file.
func Write(t testing.TB, path string, parts map[string]string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	archive := zip.NewWriter(file)
	for _, name := range slices.Sorted(maps.Keys(parts)) {
		part, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(parts[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
}
