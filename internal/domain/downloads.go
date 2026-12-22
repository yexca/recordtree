package domain

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Download labels of a record, derived from its active links and never stored.
const (
	DownloadedAll     = "all"     // Every active link is completed.
	DownloadedPartial = "partial" // Some active links are completed.
	DownloadedNone    = "none"    // No active link is completed.
	DownloadedUnknown = "unknown" // The record has no active link.
)

// DownloadLabel returns the download label of a record with that many active and completed links.
func DownloadLabel(active, completed int64) string {
	switch {
	case active == 0:
		return DownloadedUnknown
	case completed == 0:
		return DownloadedNone
	case completed < active:
		return DownloadedPartial
	default:
		return DownloadedAll
	}
}

// ParseTypeFilter reads a comma-separated list of file types. The result is nil, meaning no
// filter, when the text lists none.
func ParseTypeFilter(text string) TypeFilter {
	var types TypeFilter
	for part := range strings.SplitSeq(text, ",") {
		if part = NormalizeSearchText(part); part != "" {
			types = append(types, WithLeadingDot(part))
		}
	}
	slices.Sort(types)
	return slices.Compact(types)
}

// WithLeadingDot returns a file type in the form it is stored in.
func WithLeadingDot(fileType string) string {
	if strings.HasPrefix(fileType, ".") {
		return fileType
	}
	return "." + fileType
}

// PreviewURL shortens a URL to its two ends for display.
func PreviewURL(url string) string {
	const edge = 24
	if utf8.RuneCountInString(url) <= edge*2+3 {
		return url
	}
	runes := []rune(url)
	return string(runes[:edge]) + "..." + string(runes[len(runes)-edge:])
}
