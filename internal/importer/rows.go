package importer

import (
	"fmt"
	"strings"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/workbook"
)

// field is a column of the export. Its value is the index in exportFields.
type field int

const (
	actorRaw field = iota
	deliveryDate
	title
	entryDate
	note
	uploadTitle
	duplicateSearchRaw
	sourceName
	megaJSON
	videoSize
	audioSize
)

// exportFields lists the columns that every export must have, by field.
var exportFields = [...]struct{ name, header string }{
	actorRaw:           {"actor_raw", "Stream_Cv"},
	deliveryDate:       {"delivery_date", "Stream_Date"},
	title:              {"title", "Stream_title"},
	entryDate:          {"entry_date", "Stream_EnterDate"},
	note:               {"note", "Stream_Remark"},
	uploadTitle:        {"upload_title", "Stream_Alltitle"},
	duplicateSearchRaw: {"duplicate_search_raw", "Stream_CVSign"},
	sourceName:         {"source_name", "Stream_Planform"},
	megaJSON:           {"mega_json", "Stream_MEGALinks"},
	videoSize:          {"video_size", "Stream_MovieSize"},
	audioSize:          {"audio_size", "Stream_m4aSize"},
}

// requiredFields need a value in every row.
var requiredFields = []field{actorRaw, title, uploadTitle, megaJSON}

// unusedHeader is an export column that is known but not imported, so it is not reported as extra.
const unusedHeader = "Stream_telegram_Link"

// columns maps each field to the index of its cell.
type columns [len(exportFields)]int

// mapHeader finds the columns of the export by their headers, without regard to case, and returns
// the headers it does not know.
func mapHeader(cells []any) (mapping columns, extra []string, err error) {
	fields := map[string]field{}
	for column, export := range exportFields {
		fields[domain.CaseFold(export.header)] = field(column)
		mapping[column] = -1
	}
	seen := map[string]bool{}
	for index, cell := range cells {
		header := domain.CleanText(cell)
		if header == nil {
			continue
		}
		if seen[*header] {
			return mapping, nil, &domain.ValidationError{Message: "Duplicate Excel header: " + *header}
		}
		seen[*header] = true
		folded := domain.CaseFold(*header)
		column, known := fields[folded]
		switch {
		case !known:
			if folded != domain.CaseFold(unusedHeader) {
				extra = append(extra, *header)
			}
		case mapping[column] >= 0:
			return mapping, nil, &domain.ValidationError{
				Message: fmt.Sprintf("Duplicate Excel header for field %s: %s", exportFields[column].name, *header),
			}
		default:
			mapping[column] = index
		}
	}
	var missing []string
	for column, export := range exportFields {
		if mapping[column] < 0 {
			missing = append(missing, export.header)
		}
	}
	if missing != nil {
		return mapping, nil, &domain.ValidationError{Message: "Missing required Excel columns: " + strings.Join(missing, ", ")}
	}
	return mapping, extra, nil
}

func isEmpty(cells []any) bool {
	for _, cell := range cells {
		if domain.CleanText(cell) != nil {
			return false
		}
	}
	return true
}

// parseRow reads one row that is not empty. The first problem is the only one it reports.
func parseRow(row workbook.Row, mapping columns) (*domain.ImportRecord, *domain.ImportRowError) {
	number := row.Number
	record, err := parseCells(func(column field) any {
		if index := mapping[column]; index < len(row.Cells) {
			return row.Cells[index]
		}
		return nil
	})
	if err != nil {
		err.RowNumber = &number
		return nil, err
	}
	record.SourceRowNumber = &number
	return record, nil
}

func parseCells(value func(field) any) (*domain.ImportRecord, *domain.ImportRowError) {
	var texts [len(exportFields)]*string
	for column := range texts {
		texts[column] = domain.CleanText(value(field(column)))
	}
	for _, column := range requiredFields {
		if texts[column] == nil {
			name := exportFields[column].name
			return nil, rowError("required_field_missing", "Required field is missing: "+name, &name)
		}
	}
	var dates [2]*string
	for i, column := range []field{deliveryDate, entryDate} {
		date, err := domain.NormalizeDate(value(column))
		if err != nil {
			raw := texts[column]
			if text, ok := value(column).(string); ok {
				raw = &text // With its surrounding whitespace.
			}
			return nil, rowError("date_invalid", err.Error(), raw)
		}
		dates[i] = date
	}
	links, err := parseLinks(*texts[megaJSON])
	if err != nil {
		return nil, err
	}
	record := &domain.ImportRecord{
		ActorRaw:           *texts[actorRaw],
		DeliveryDate:       dates[0],
		Title:              *texts[title],
		EntryDate:          dates[1],
		Note:               texts[note],
		UploadTitle:        *texts[uploadTitle],
		DuplicateSearchRaw: texts[duplicateSearchRaw],
		Links:              links,
	}
	if source := texts[sourceName]; source != nil {
		record.SourceName = *source
	}
	record.SizeRaw, record.SizeBytes = combineSizes(texts[videoSize], texts[audioSize])
	return record, nil
}

// combineSizes joins the texts of the sizes that are present and adds their bytes. A size that
// cannot be read leaves the sum unknown.
func combineSizes(video, audio *string) (text *string, bytes *int64) {
	var parts []string
	var sum int64
	readable := true
	for _, size := range []struct {
		label string
		text  *string
	}{{"video", video}, {"audio", audio}} {
		if size.text == nil {
			continue
		}
		parts = append(parts, size.label+" "+*size.text)
		if parsed := domain.ParseSizeText(*size.text); parsed != nil && sum+*parsed >= sum {
			sum += *parsed
		} else {
			readable = false
		}
	}
	if parts == nil {
		return nil, nil
	}
	if readable {
		bytes = &sum
	}
	return new(strings.Join(parts, ", ")), bytes
}

// rowError is a row-level error. parseRow adds the row number.
func rowError(errorType, message string, rawValue *string) *domain.ImportRowError {
	return &domain.ImportRowError{ErrorType: errorType, Message: message, RawValue: rawValue}
}
