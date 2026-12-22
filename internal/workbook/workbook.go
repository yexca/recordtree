// Package workbook reads the active sheet of an .xlsx or .xlsm file as a stream of rows.
//
// The values of a row decide which stored record it updates, so a cell must keep the value that it
// has here. testdata/workbook.json records these values.
package workbook

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"
)

// Sheet is the active sheet of an open workbook.
type Sheet struct {
	archive       *zip.ReadCloser
	source        io.ReadCloser
	decoder       *xml.Decoder
	sharedStrings []string
	styles        []numberStyle // By style id.
	epoch         time.Time     // Day 0 of date cells.
	lastRow       int64         // As declared; 0 means unknown.
}

// relationship links a part of the package to another one.
type relationship struct {
	ID     string `xml:"Id,attr"`
	Type   string `xml:"Type,attr"`
	Target string `xml:"Target,attr"`
}

// hasType reports whether the relationship type ends with name. Its prefix depends on the edition
// of the standard.
func (r relationship) hasType(name string) bool { return strings.HasSuffix(r.Type, "/"+name) }

// Open opens the active sheet of the workbook at path and reads it up to its first row.
func Open(path string) (*Sheet, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("open workbook: %w", err)
	}
	sheet := &Sheet{archive: archive}
	if err := sheet.open(); err != nil {
		return nil, errors.Join(fmt.Errorf("open workbook: %w", err), sheet.Close())
	}
	return sheet, nil
}

// Close closes the file.
func (s *Sheet) Close() error {
	var err error
	if s.source != nil {
		err = s.source.Close()
	}
	return errors.Join(err, s.archive.Close())
}

// LastRow returns the number of the last row that the sheet declares, or 0 when it declares none.
// It is known before any row is read, and it can be wrong, so Rows does not stop there.
func (s *Sheet) LastRow() int64 { return s.lastRow }

func (s *Sheet) open() error {
	packageParts, err := s.relationships("")
	if err != nil {
		return err
	}
	workbookPart := ""
	for _, part := range packageParts {
		if part.hasType("officeDocument") {
			workbookPart = part.Target
		}
	}
	if workbookPart == "" {
		return errors.New("the file contains no workbook")
	}
	parts, err := s.relationships(workbookPart)
	if err != nil {
		return err
	}
	for _, part := range parts {
		switch {
		case part.hasType("sharedStrings"):
			err = s.readPart(part.Target, s.readSharedStrings)
		case part.hasType("styles"):
			err = s.readPart(part.Target, s.readStyles)
		}
		if err != nil {
			return err
		}
	}
	sheetPart, err := s.readWorkbook(workbookPart, parts)
	if err != nil {
		return err
	}
	s.source, err = s.archive.Open(sheetPart)
	if err != nil {
		return err
	}
	s.decoder = xml.NewDecoder(s.source)
	return s.readSheetHead()
}

// readWorkbook sets the date system and returns the part name of the active sheet.
func (s *Sheet) readWorkbook(name string, parts []relationship) (string, error) {
	var workbook struct {
		Properties struct {
			Date1904 xmlBool `xml:"date1904,attr"`
		} `xml:"workbookPr"`
		Views []struct {
			ActiveTab *int `xml:"activeTab,attr"`
		} `xml:"bookViews>workbookView"`
		Sheets []struct {
			ID string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := s.readPart(name, func(d *xml.Decoder) error { return d.Decode(&workbook) }); err != nil {
		return "", err
	}
	s.epoch = time.Date(1899, time.December, 30, 0, 0, 0, 0, time.UTC)
	if workbook.Properties.Date1904 {
		s.epoch = time.Date(1904, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	var sheets []string // Relationship ids. Some old files hold sheet elements without one.
	for _, sheet := range workbook.Sheets {
		if sheet.ID != "" {
			sheets = append(sheets, sheet.ID)
		}
	}
	active := 0
	for _, view := range workbook.Views {
		if view.ActiveTab != nil {
			active = *view.ActiveTab
			break
		}
	}
	if active < 0 || active >= len(sheets) {
		return "", errors.New("the workbook has no active sheet")
	}
	for _, part := range parts {
		if part.ID == sheets[active] {
			if !part.hasType("worksheet") {
				return "", errors.New("the active sheet does not hold cells")
			}
			return part.Target, nil
		}
	}
	return "", errors.New("the active sheet is missing from the file")
}

// relationships returns the relationships of a part, or of the package for an empty name, with
// targets as names in the archive.
func (s *Sheet) relationships(name string) ([]relationship, error) {
	folder, base := path.Split(name)
	var list struct {
		Items []relationship `xml:"Relationship"`
	}
	if err := s.readPart(folder+"_rels/"+base+".rels", func(d *xml.Decoder) error { return d.Decode(&list) }); err != nil {
		return nil, err
	}
	for i := range list.Items {
		target := list.Items[i].Target
		if !strings.HasPrefix(target, "/") {
			target = path.Join(folder, target)
		}
		list.Items[i].Target = strings.TrimPrefix(target, "/")
	}
	return list.Items, nil
}

// readPart opens a part of the package and passes it to read.
func (s *Sheet) readPart(name string, read func(d *xml.Decoder) error) error {
	part, err := s.archive.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is missing from the file", name)
	}
	if err != nil {
		return err
	}
	defer part.Close()
	if err := read(xml.NewDecoder(part)); err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	return nil
}

// xmlBool is an xsd:boolean attribute.
type xmlBool bool

func (b *xmlBool) UnmarshalText(text []byte) error {
	*b = string(text) == "1" || string(text) == "true"
	return nil
}
