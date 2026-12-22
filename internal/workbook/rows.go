package workbook

import (
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"iter"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// Row is one row of a sheet.
type Row struct {
	Number int64 // Counted from 1.
	// Cells holds the values from column A on, up to the last cell of the row. Rows reuses it for
	// the next row. A value is one of
	//
	//   - nil for an empty cell
	//   - string for text, and for a time of day or a duration, written like "03:04:05"
	//   - int64 or float64, depending on how the file writes the number. An integer that does not fit
	//     is a string of its digits
	//   - bool
	//   - time.Time for a date, in UTC
	//   - Error for an error
	Cells []any
}

// Error is the value of a cell that holds an error, such as "#N/A".
type Error string

// Rows returns the rows of the sheet in order. A file can leave out empty rows, so the numbers can
// have gaps. An error ends the sequence. Rows can be used once.
//
// The sheet is read to its end also when the rows end earlier, because a damaged file must not pass
// for a shorter one.
func (s *Sheet) Rows() iter.Seq2[Row, error] {
	return func(yield func(Row, error) bool) {
		var row Row
		previous, last := int64(0), int64(0) // Number of the row element before, and of the row yielded last.
		for {
			element, err := s.nextStart()
			if errors.Is(err, io.EOF) {
				return
			}
			if err == nil && element.Name.Local != "row" {
				if element.Name.Local != "sheetData" {
					err = s.decoder.Skip()
				}
				if err == nil {
					continue
				}
			}
			if err == nil {
				row.Number, err = rowNumber(element, previous)
			}
			if err == nil {
				previous = row.Number
				row.Cells, err = s.readCells(row.Cells[:0])
			}
			if err != nil {
				yield(Row{}, fmt.Errorf("read sheet after row %d: %w", last, err))
				return
			}
			// A row that is out of order or outside of the declared size does not count.
			if row.Number <= last || s.bounds.lastRow > 0 && row.Number > s.bounds.lastRow {
				continue
			}
			last = row.Number
			if !yield(row, nil) {
				return
			}
		}
	}
}

// nextStart returns the next start element.
func (s *Sheet) nextStart() (xml.StartElement, error) {
	for {
		token, err := s.decoder.Token()
		if err != nil {
			return xml.StartElement{}, err
		}
		if element, ok := token.(xml.StartElement); ok {
			return element, nil
		}
	}
}

// readSheetHead reads up to the cells and keeps the size that the sheet declares.
func (s *Sheet) readSheetHead() error {
	for {
		element, err := s.nextStart()
		if errors.Is(err, io.EOF) {
			return nil // A sheet without cells.
		}
		if err != nil {
			return fmt.Errorf("read sheet: %w", err)
		}
		switch element.Name.Local {
		case "sheetData":
			return nil
		case "dimension":
			if s.bounds, err = parseDimension(attribute(element, "ref")); err != nil {
				return err
			}
		}
	}
}

// rowNumber returns the number of a row element. A row without one follows the previous row.
func rowNumber(row xml.StartElement, previous int64) (int64, error) {
	text := attribute(row, "r")
	if text == "" {
		return previous + 1, nil
	}
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid row number %q", text)
	}
	return number, nil
}

// readCells appends the values of a row to cells, up to the end of the row element.
func (s *Sheet) readCells(cells []any) ([]any, error) {
	column := 0
	for {
		token, err := s.decoder.Token()
		if err != nil {
			return cells, err
		}
		switch token := token.(type) {
		case xml.EndElement:
			return cells, nil
		case xml.StartElement:
			if token.Name.Local != "c" {
				if err := s.decoder.Skip(); err != nil {
					return cells, err
				}
				continue
			}
			column++ // A cell without a reference follows the previous one.
			reference := attribute(token, "r")
			if reference != "" {
				if column, err = cellColumn(reference); err != nil {
					return cells, err
				}
			}
			value, err := s.readCell(token)
			if err != nil {
				return cells, fmt.Errorf("cell %s: %w", reference, err)
			}
			if s.bounds.lastColumn > 0 && column > s.bounds.lastColumn {
				continue
			}
			for len(cells) < column {
				cells = append(cells, nil)
			}
			cells[column-1] = value
		}
	}
}

// readCell returns the value of a cell, up to the end of its element.
func (s *Sheet) readCell(cell xml.StartElement) (any, error) {
	kind, style := attribute(cell, "t"), attribute(cell, "s")
	var value, inline string
	for {
		token, err := s.decoder.Token()
		if err != nil {
			return nil, err
		}
		switch token := token.(type) {
		case xml.EndElement:
			if kind == "inlineStr" {
				return textOrEmpty(inline), nil
			}
			return s.cellValue(kind, style, value)
		case xml.StartElement:
			switch token.Name.Local {
			case "v":
				value, err = elementText(s.decoder)
			case "is":
				inline, err = richText(s.decoder)
			default: // Such as a formula, whose last result is in v.
				err = s.decoder.Skip()
			}
			if err != nil {
				return nil, err
			}
		}
	}
}

func (s *Sheet) cellValue(kind, style, text string) (any, error) {
	if text == "" {
		return nil, nil
	}
	switch kind {
	case "", "n":
		number, err := parseNumber(text)
		if err != nil {
			return nil, err
		}
		return s.styled(number, style), nil
	case "s":
		index, err := strconv.Atoi(strings.TrimSpace(text))
		if err != nil || index < 0 || index >= len(s.sharedStrings) {
			return nil, fmt.Errorf("invalid shared string %q", text)
		}
		return textOrEmpty(s.sharedStrings[index]), nil
	case "b":
		number, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid boolean %q", text)
		}
		return number != 0, nil
	case "e":
		return Error(text), nil
	case "d":
		return parseISODate(text)
	default: // "str", the text result of a formula.
		return text, nil
	}
}

func textOrEmpty(text string) any {
	if text == "" {
		return nil
	}
	return text
}

// parseNumber returns an int64 for digits alone and a float64 for the other forms of a number.
func parseNumber(text string) (any, error) {
	text = strings.TrimSpace(text)
	if strings.ContainsAny(text, ".eE") {
		number, err := strconv.ParseFloat(text, 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return nil, fmt.Errorf("invalid number %q", text)
		}
		return number, nil
	}
	number, err := strconv.ParseInt(text, 10, 64)
	if err == nil {
		return number, nil
	}
	if integer, ok := new(big.Int).SetString(text, 10); ok {
		return integer.String(), nil
	}
	return nil, fmt.Errorf("invalid number %q", text)
}

// readSharedStrings reads the texts that cells refer to by index.
func (s *Sheet) readSharedStrings(d *xml.Decoder) error {
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if element, ok := token.(xml.StartElement); ok && element.Name.Local == "si" {
			text, err := richText(d)
			if err != nil {
				return err
			}
			// openpyxl removes the escape of an underscore from shared strings and leaves other
			// escapes, such as _x000D_, as they are written.
			s.sharedStrings = append(s.sharedStrings, strings.ReplaceAll(text, "x005F_", ""))
		}
	}
}

// richText returns the text of a string item without its formatting and phonetic hints, up to the
// end of the element.
func richText(d *xml.Decoder) (string, error) {
	text := ""
	for {
		token, err := d.Token()
		if err != nil {
			return "", err
		}
		switch token := token.(type) {
		case xml.EndElement:
			return text, nil
		case xml.StartElement:
			part := ""
			switch token.Name.Local {
			case "t":
				part, err = elementText(d)
			case "r": // A run holds its text in the same way.
				part, err = richText(d)
			default:
				err = d.Skip()
			}
			if err != nil {
				return "", err
			}
			text += part
		}
	}
}

// elementText returns the text directly inside an element, up to its end.
func elementText(d *xml.Decoder) (string, error) {
	text := ""
	for {
		token, err := d.Token()
		if err != nil {
			return "", err
		}
		switch token := token.(type) {
		case xml.EndElement:
			return text, nil
		case xml.StartElement:
			if err := d.Skip(); err != nil {
				return "", err
			}
		case xml.CharData:
			text += string(token)
		}
	}
}

func attribute(element xml.StartElement, name string) string {
	for _, attribute := range element.Attr {
		if attribute.Name.Local == name && attribute.Name.Space == "" {
			return attribute.Value
		}
	}
	return ""
}

// dimension is the size that a sheet declares. 0 means unknown.
type dimension struct {
	lastRow    int64
	lastColumn int
}

var dimensionPattern = regexp.MustCompile(`^\$?([A-Za-z]{1,3})?\$?([0-9]+)?(?::\$?([A-Za-z]{1,3})?\$?([0-9]+)?)?$`)

// parseDimension reads a range such as "A1:L20". A single cell is a range that ends there.
func parseDimension(ref string) (dimension, error) {
	parts := dimensionPattern.FindStringSubmatch(ref)
	if parts == nil {
		return dimension{}, fmt.Errorf("invalid sheet dimension %q", ref)
	}
	var size dimension
	if column := cmp.Or(parts[3], parts[1]); column != "" {
		size.lastColumn = columnNumber(column)
	}
	if row := cmp.Or(parts[4], parts[2]); row != "" {
		var err error
		if size.lastRow, err = strconv.ParseInt(row, 10, 64); err != nil {
			return dimension{}, fmt.Errorf("invalid sheet dimension %q", ref)
		}
	}
	return size, nil
}

// cellColumn returns the column of a reference such as "B12", counted from 1.
func cellColumn(reference string) (int, error) {
	letters := strings.TrimRight(reference, "0123456789")
	if letters == reference || len(letters) == 0 || len(letters) > 3 {
		return 0, fmt.Errorf("invalid cell reference %q", reference)
	}
	column := columnNumber(letters)
	if column <= 0 {
		return 0, fmt.Errorf("invalid cell reference %q", reference)
	}
	return column, nil
}

// columnNumber converts column letters, or returns 0 when there are other characters.
func columnNumber(letters string) int {
	number := 0
	for _, letter := range strings.ToUpper(letters) {
		if letter < 'A' || letter > 'Z' {
			return 0
		}
		number = number*26 + int(letter-'A') + 1
	}
	return number
}
