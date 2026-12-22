package domain

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// DefaultDownloadFolderTemplate puts each record in its own folder below its actor.
const DefaultDownloadFolderTemplate = "{actor_safe_name}/{record_group_id}"

// TemplateVariable is one variable a download folder template may use.
type TemplateVariable struct {
	Name        string
	Description string
}

// DownloadTemplateVariables lists the template variables in the order the settings page shows them.
func DownloadTemplateVariables() []TemplateVariable {
	return []TemplateVariable{
		{"actor_safe_name", "Actor name cleaned for folder names"},
		{"actor", "Actor name cleaned for folder names"},
		{"record_group_id", "Record group id"},
		{"source", "Source/platform name cleaned for folder names"},
		{"source_key", "Stable source key"},
		{"title_safe", "Title cleaned for folder names"},
		{"title", "Title cleaned for folder names"},
		{"delivery_date", "Delivery date"},
		{"entry_date", "Entry date"},
	}
}

// DownloadTemplateContext holds the record values a download folder template can refer to.
type DownloadTemplateContext struct {
	RecordGroupID int64
	Actor         string
	Title         string
	Source        string
	SourceKey     string
	DeliveryDate  *string
	EntryDate     *string
}

var (
	templateToken      = regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)
	drivePrefix        = regexp.MustCompile(`^[A-Za-z]:`)
	unsafeSegmentChars = regexp.MustCompile(`[<>:"\\|?*\x00-\x1f]`)
	spaceRun           = regexp.MustCompile(spaceClass + `+`)
	windowsReserved    = regexp.MustCompile(`^(?i:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])$`)
)

// NormalizeDownloadFolderTemplate returns the template with forward slashes and without empty
// parts. A template that is empty, absolute, leaves the downloads directory, or uses an unknown
// variable is a ValidationError.
func NormalizeDownloadFolderTemplate(template string) (string, error) {
	text := strings.Trim(strings.ReplaceAll(Strip(template), `\`, "/"), "/")
	if text == "" {
		return "", &ValidationError{Message: "Download folder template must not be empty."}
	}
	if drivePrefix.MatchString(text) {
		return "", &ValidationError{Message: "Download folder template must be relative to the downloads directory."}
	}

	var parts []string
	for part := range strings.SplitSeq(text, "/") {
		if part = Strip(part); part != "" {
			parts = append(parts, part)
		}
	}
	if slices.Contains(parts, "..") {
		return "", &ValidationError{Message: "Download folder template must not contain '..'."}
	}
	var unknown []string
	for _, token := range templateToken.FindAllStringSubmatch(text, -1) {
		if !slices.ContainsFunc(DownloadTemplateVariables(), func(v TemplateVariable) bool { return v.Name == token[1] }) {
			unknown = append(unknown, token[1])
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return "", &ValidationError{
			Message: "Unknown download folder template variable(s): {" + strings.Join(slices.Compact(unknown), "}, {") + "}",
		}
	}
	return strings.Join(parts, "/"), nil
}

// RenderDownloadFolderTemplate returns the folder of a record relative to the downloads directory,
// with the separators of the running system.
func RenderDownloadFolderTemplate(template string, context DownloadTemplateContext) (string, error) {
	normalized, err := NormalizeDownloadFolderTemplate(template)
	if err != nil {
		return "", err
	}
	values := templateValues(context)
	var parts []string
	for part := range strings.SplitSeq(normalized, "/") {
		rendered := part
		for _, token := range templateToken.FindAllStringSubmatch(part, -1) {
			rendered = strings.ReplaceAll(rendered, token[0], values[token[1]])
		}
		parts = append(parts, SafePathSegment(rendered, "Unknown"))
	}
	return filepath.Join(parts...), nil
}

// SafePathSegment turns value into one folder name that every supported system accepts, or
// fallback when nothing of it is left.
func SafePathSegment(value, fallback string) string {
	text := strings.NewReplacer("/", " ", `\`, " ").Replace(Strip(value))
	text = unsafeSegmentChars.ReplaceAllString(text, "_")
	text = strings.Trim(spaceRun.ReplaceAllString(text, " "), " .")
	if text == "" {
		text = fallback
	}
	if windowsReserved.MatchString(text) {
		text += "_"
	}
	return text
}

func templateValues(context DownloadTemplateContext) map[string]string {
	id := strconv.FormatInt(context.RecordGroupID, 10)
	actor := SafePathSegment(context.Actor, "Unknown Actor")
	title := SafePathSegment(context.Title, "Record "+id)
	return map[string]string{
		"actor_safe_name": actor,
		"actor":           actor,
		"record_group_id": id,
		"source":          SafePathSegment(context.Source, "Unknown Source"),
		"source_key":      SafePathSegment(context.SourceKey, id),
		"title_safe":      title,
		"title":           title,
		"delivery_date":   dateSegment(context.DeliveryDate),
		"entry_date":      dateSegment(context.EntryDate),
	}
}

func dateSegment(date *string) string {
	if date == nil {
		return "undated"
	}
	return SafePathSegment(*date, "undated")
}
