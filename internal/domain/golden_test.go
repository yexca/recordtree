package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yexca/recordtree/internal/golden"
)

type goldenDomain struct {
	UnicodeVersion   string                 `json:"unicode_version"`
	Models           map[string][][2]string `json:"models"`
	Whitespace       string                 `json:"whitespace"`
	CaseFoldSHA256   string                 `json:"case_fold_sha256"`
	JSONStringSHA256 string                 `json:"json_string_sha256"`

	TemplateVariables      [][2]string                      `json:"template_variables"`
	CleanText              []golden.Case[map[string]string] `json:"clean_text"`
	NormalizeSearchText    []golden.Case[string]            `json:"normalize_search_text"`
	NormalizeDate          []golden.Case[map[string]string] `json:"normalize_date"`
	SplitFileType          []golden.Case[map[string]string] `json:"split_file_type"`
	BuildSourceKey         []golden.Case[ImportRecord]      `json:"build_source_key"`
	ParseSizeText          []golden.Case[string]            `json:"parse_size_text"`
	CalculateMargin        []golden.Case[[3]int64]          `json:"calculate_margin"`
	CalculateRequiredBytes []golden.Case[[3]int64]          `json:"calculate_required_bytes"`
	FormatBytes            []golden.Case[*int64]            `json:"format_bytes"`
	NormalizeTemplate      []golden.Case[string]            `json:"normalize_template"`
	RenderTemplate         []golden.Case[templateCase]      `json:"render_template"`
	SafePathSegment        []golden.Case[string]            `json:"safe_path_segment"`
	ParseTypeFilter        []golden.Case[string]            `json:"parse_type_filter"`
	PreviewURL             []golden.Case[string]            `json:"preview_url"`
	DownloadLabel          []golden.Case[[2]int64]          `json:"download_label"`
}

type templateCase struct {
	Template string `json:"template"`
	Context  struct {
		RecordGroupID int64   `json:"record_group_id"`
		Actor         string  `json:"actor"`
		Title         string  `json:"title"`
		Source        string  `json:"source"`
		SourceKey     string  `json:"source_key"`
		DeliveryDate  *string `json:"delivery_date"`
		EntryDate     *string `json:"entry_date"`
	} `json:"context"`
}

// typedValue decodes the typed inputs of the golden file into cell values.
func typedValue(t *testing.T, value map[string]string) any {
	t.Helper()
	var decoded any
	var err error
	for kind, text := range value {
		switch kind {
		case "none":
			decoded = nil
		case "str":
			decoded = text
		case "bool":
			decoded = text == "true"
		case "int":
			decoded, err = strconv.ParseInt(text, 10, 64)
		case "float":
			decoded, err = strconv.ParseFloat(text, 64)
		case "datetime":
			decoded, err = time.Parse("2006-01-02T15:04:05", text)
		default:
			t.Fatalf("unknown kind %q", kind)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

// certain adapts a function that cannot fail.
func certain[In, Out any](function func(In) Out) func(In) (Out, error) {
	return func(in In) (Out, error) { return function(in), nil }
}

func TestRulesMatchPython(t *testing.T) {
	want := golden.Load[goldenDomain](t, "domain.json")
	typed := func(function func(any) any) func(map[string]string) (any, error) {
		return func(in map[string]string) (any, error) { return function(typedValue(t, in)), nil }
	}

	golden.Run(t, "CleanText", want.CleanText, typed(func(value any) any { return CleanText(value) }))
	golden.Run(t, "NormalizeSearchText", want.NormalizeSearchText, certain(NormalizeSearchText))
	golden.Run(t, "NormalizeDate", want.NormalizeDate, func(in map[string]string) (*string, error) {
		return NormalizeDate(typedValue(t, in))
	})
	golden.Run(t, "SplitFileType", want.SplitFileType, typed(func(value any) any {
		fileName, fileType := SplitFileType(value)
		return []*string{fileName, fileType}
	}))
	golden.Run(t, "BuildSourceKey", want.BuildSourceKey, certain(func(record ImportRecord) string {
		return BuildSourceKey(&record)
	}))
	golden.Run(t, "ParseSizeText", want.ParseSizeText, certain(ParseSizeText))
	golden.Run(t, "CalculateMargin", want.CalculateMargin, certain(func(in [3]int64) int64 {
		return CalculateMargin(in[0], in[1], in[2])
	}))
	golden.Run(t, "CalculateRequiredBytes", want.CalculateRequiredBytes, certain(func(in [3]int64) int64 {
		return CalculateRequiredBytes(in[0], in[1], in[2])
	}))
	golden.Run(t, "FormatBytes", want.FormatBytes, certain(FormatBytes))
	golden.Run(t, "NormalizeDownloadFolderTemplate", want.NormalizeTemplate, NormalizeDownloadFolderTemplate)
	golden.Run(t, "RenderDownloadFolderTemplate", want.RenderTemplate, func(in templateCase) (string, error) {
		folder, err := RenderDownloadFolderTemplate(in.Template, DownloadTemplateContext(in.Context))
		return filepath.ToSlash(folder), err
	})
	golden.Run(t, "SafePathSegment", want.SafePathSegment, certain(func(value string) string {
		return SafePathSegment(value, "Unknown")
	}))
	golden.Run(t, "ParseTypeFilter", want.ParseTypeFilter, certain(ParseTypeFilter))
	golden.Run(t, "PreviewURL", want.PreviewURL, certain(PreviewURL))
	golden.Run(t, "DownloadLabel", want.DownloadLabel, certain(func(in [2]int64) string {
		return DownloadLabel(in[0], in[1])
	}))

	var variables [][2]string
	for _, variable := range DownloadTemplateVariables() {
		variables = append(variables, [2]string{variable.Name, variable.Description})
	}
	if !slices.Equal(variables, want.TemplateVariables) {
		t.Errorf("template variables: got %q\nwant %q", variables, want.TemplateVariables)
	}
}

// TestCharacterRulesMatchPython covers every code point, because source keys are hashes of folded
// and JSON-encoded text.
func TestCharacterRulesMatchPython(t *testing.T) {
	want := golden.Load[goldenDomain](t, "domain.json")
	var whitespace strings.Builder
	folded, encoded := sha256.New(), sha256.New()
	for r := range rune(utf8.MaxRune + 1) {
		if !utf8.ValidRune(r) {
			continue
		}
		if IsSpace(r) {
			whitespace.WriteRune(r)
		}
		text := string(r)
		if stripped := Strip(text) == ""; stripped != spaceRun.MatchString(text) {
			t.Errorf("spaceClass disagrees with IsSpace on %U", r)
		}
		io.WriteString(folded, CaseFold(text)+"\n")
		data, err := json.Marshal(text)
		if err != nil {
			t.Fatal(err)
		}
		encoded.Write(append(data, '\n'))
	}
	if whitespace.String() != want.Whitespace {
		t.Errorf("whitespace: got %+q\nwant %+q", whitespace.String(), want.Whitespace)
	}
	if got := hex.EncodeToString(folded.Sum(nil)); got != want.CaseFoldSHA256 {
		t.Errorf("CaseFold differs from str.casefold of Unicode %s", want.UnicodeVersion)
	}
	if got := hex.EncodeToString(encoded.Sum(nil)); got != want.JSONStringSHA256 {
		t.Error("JSON strings differ from json.dumps")
	}
}

func TestModelsMatchPythonDataclasses(t *testing.T) {
	types := []any{
		LinkItem{}, ImportRecord{}, ImportStats{}, ImportProgress{}, ImportResult{}, InitResult{},
		ActorSummary{}, SourceSummary{}, ActorPage{}, SourcePage{}, RecordSummary{}, RecordPage{},
		LinkSummary{}, RecordDetail{}, ImportSummary{}, ImportDetail{}, ImportErrorSummary{},
		ImportPage{}, ImportErrorPage{}, DownloadSummary{}, DownloadDetail{}, DownloadItemDetail{},
		DownloadPage{}, StatsResult{}, BackupSummary{}, MaintenanceSummary{}, MaintenanceActionResult{},
		IntegrityResult{}, OrphanReport{}, DownloadLink{}, DownloadPlan{}, MegaCommandResult{},
		MegaLoginStatus{}, MegaCommandStatus{}, MegaAccountStatus{}, DoctorCheck{}, DoctorResult{},
		DownloadExecutionResult{}, ActorDownloadResult{},
	}
	// The schema declares these columns NOT NULL, so Go does not make them optional.
	neverNull := []string{"RecordSummary.actor", "RecordSummary.source"}
	pages := map[string]string{
		"RecordSummary": "RecordPage", "SourceSummary": "SourcePage", "ImportDetail": "ImportPage",
		"ImportErrorSummary": "ImportErrorPage", "DownloadDetail": "DownloadPage",
	}
	scalars := map[string]string{"int": "int64", "str": "string", "Path": "string", "bool": "bool"}

	want := golden.Load[goldenDomain](t, "domain.json").Models
	for _, value := range types {
		goType := reflect.TypeOf(value)
		name := goType.Name()
		if element, ok := strings.CutPrefix(name, "Page["); ok {
			name = pages[strings.TrimSuffix(element[strings.LastIndexByte(element, '.')+1:], "]")]
		}
		wantFields, ok := want[name]
		if !ok {
			t.Errorf("%s has no Python dataclass", name)
			continue
		}
		delete(want, name)
		fields := jsonFields(goType)
		if len(fields) != len(wantFields) {
			t.Errorf("%s has %d fields, want %d", name, len(fields), len(wantFields))
			continue
		}
		for i, field := range fields {
			jsonName, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			pythonName, pythonType := wantFields[i][0], wantFields[i][1]
			if jsonName != pythonName {
				t.Errorf("%s field %d is %q, want %q", name, i, jsonName, pythonName)
				continue
			}
			pythonType, optional := strings.CutSuffix(pythonType, " | None")
			fieldType := field.Type
			switch {
			case fieldType.Kind() == reflect.Pointer:
				fieldType = fieldType.Elem()
				if !optional {
					t.Errorf("%s.%s is a pointer, but Python type %s is never None", name, jsonName, pythonType)
				}
			case optional && fieldType != reflect.TypeFor[TypeFilter]() && !slices.Contains(neverNull, name+"."+jsonName):
				t.Errorf("%s.%s must be able to be null", name, jsonName)
			}
			if scalar, ok := scalars[pythonType]; ok && fieldType.Name() != scalar {
				t.Errorf("%s.%s is %s, want %s", name, jsonName, fieldType, scalar)
			}
		}
	}
	for name := range want {
		t.Errorf("Python dataclass %s has no Go type in this test", name)
	}
}

// jsonFields returns the fields of a struct in JSON order, with embedded structs flattened.
func jsonFields(structType reflect.Type) []reflect.StructField {
	var fields []reflect.StructField
	for field := range structType.Fields() {
		if field.Anonymous {
			fields = append(fields, jsonFields(field.Type)...)
		} else {
			fields = append(fields, field)
		}
	}
	return fields
}

func TestEmptyValuesEncodeForTheFrontend(t *testing.T) {
	for _, test := range []struct {
		value any
		want  string
	}{
		{RecordPage{Page: 1, PageSize: 50}, `{"items":[],"page":1,"page_size":50,"total":0,"total_pages":0}`},
		{
			ActorPage{Page: NewPage([]ActorSummary{}, 2, 10, 11), FavoriteTotal: 3},
			`{"items":[],"page":2,"page_size":10,"total":11,"total_pages":2,"favorite_total":3}`,
		},
		{
			DownloadPlan{RecordGroupID: 1, TypeFilter: TypeFilter{".mp4"}},
			`{"record_group_id":1,"output_dir":"","actor":"","title":"","selected_links":[],"selected_bytes":0,` +
				`"margin_bytes":0,"required_bytes":0,"free_bytes_before":null,"include_par2":false,"type_filter":[".mp4"]}`,
		},
	} {
		data, err := json.Marshal(test.value)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != test.want {
			t.Errorf("got  %s\nwant %s", data, test.want)
		}
	}
	data, err := json.Marshal(DownloadPlan{})
	if err != nil {
		t.Fatal(err)
	}
	var plan struct {
		TypeFilter jsontext.Value `json:"type_filter"`
	}
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	if string(plan.TypeFilter) != "null" {
		t.Errorf("no type filter encodes as %s, want null", plan.TypeFilter)
	}
}

func TestMarginsSaturateInsteadOfOverflowing(t *testing.T) {
	if got := CalculateMargin(math.MaxInt64, 200, 0); got != math.MaxInt64 {
		t.Errorf("percent margin = %d", got)
	}
	if got := CalculateMargin(0, 0, math.MaxInt64); got != math.MaxInt64 {
		t.Errorf("minimum margin = %d", got)
	}
	if got := CalculateRequiredBytes(math.MaxInt64, 5, 0); got != math.MaxInt64 {
		t.Errorf("required bytes = %d", got)
	}
	if got := CalculateMargin(math.MaxInt64, 100, 0); got != math.MaxInt64 {
		t.Errorf("full margin = %d", got)
	}
}
