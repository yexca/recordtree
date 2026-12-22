package store

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/yexca/recordtree/internal/domain"
)

const (
	// DefaultLimit is the page size when the user names none.
	DefaultLimit = 50
	// MaxLimit caps every limit and page size, and the length of an id list.
	MaxLimit = 500
	// DefaultRecordSort and DefaultActorSort apply when the user names no order.
	DefaultRecordSort = "delivered_desc"
	DefaultActorSort  = "name_asc"
)

// sortOrder is one order the user can choose by name.
type sortOrder struct{ name, sql string }

var recordSorts = []sortOrder{
	{"delivered_desc", `rg.delivery_date DESC, rg.entry_date DESC, rg.id DESC`},
	{"delivered_asc", `rg.delivery_date IS NULL, rg.delivery_date ASC, rg.entry_date ASC, rg.id ASC`},
	{"size_desc", `COALESCE(rg.size_bytes, 0) DESC, rg.id DESC`},
	{"size_asc", `COALESCE(rg.size_bytes, 0) ASC, rg.id ASC`},
	{"id_desc", `rg.id DESC`},
	{"id_asc", `rg.id ASC`},
	{"title_asc", `rg.title COLLATE NOCASE ASC, rg.id ASC`},
	{"title_desc", `rg.title COLLATE NOCASE DESC, rg.id DESC`},
}

var actorSorts = []sortOrder{
	{"name_asc", `a.name COLLATE NOCASE ASC, a.id ASC`},
	{"name_desc", `a.name COLLATE NOCASE DESC, a.id DESC`},
	{"records_desc", `record_count DESC, a.name COLLATE NOCASE ASC, a.id ASC`},
	{"records_asc", `record_count ASC, a.name COLLATE NOCASE ASC, a.id ASC`},
	{"id_desc", `a.id DESC`},
	{"id_asc", `a.id ASC`},
}

func orderSQL(sorts []sortOrder, name string) (string, error) {
	names := make([]string, len(sorts))
	for i, sort := range sorts {
		if sort.name == name {
			return sort.sql, nil
		}
		names[i] = sort.name
	}
	return "", &domain.ValidationError{Message: "Sort must be one of: " + strings.Join(names, ", ") + "."}
}

// NormalizeLimit caps a limit at MaxLimit. A limit below 1 is a ValidationError.
func NormalizeLimit(limit int64) (int64, error) {
	if limit < 1 {
		return 0, &domain.ValidationError{Message: "Limit must be at least 1."}
	}
	return min(limit, MaxLimit), nil
}

// NormalizePage checks a page number, which starts at 1, and caps its size at MaxLimit. It returns
// the size and the offset of the page's first row.
func NormalizePage(page, pageSize int64) (limit, offset int64, err error) {
	if page < 1 {
		return 0, 0, &domain.ValidationError{Message: "Page must be at least 1."}
	}
	limit, err = NormalizeLimit(pageSize)
	if err != nil {
		return 0, 0, err
	}
	if page > math.MaxInt64/limit {
		return limit, math.MaxInt64, nil // Behind every row.
	}
	return limit, (page - 1) * limit, nil
}

// conditions collects the terms of a WHERE clause with their arguments.
type conditions struct {
	terms     []string
	arguments []any
}

func (c *conditions) add(term string, arguments ...any) {
	c.terms = append(c.terms, term)
	c.arguments = append(c.arguments, arguments...)
}

func (c *conditions) sql() string {
	if len(c.terms) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(c.terms, "\n\tAND ")
}

// Conditions on a link dl.
const (
	linkCompleted = `EXISTS (SELECT 1 FROM download_items di WHERE di.link_id = dl.id AND di.status = 'completed')`
	linkOfRecord  = `SELECT 1 FROM download_links dl WHERE dl.record_group_id = rg.id AND dl.is_deleted = 0`
)

// Conditions on a record rg. Testing for the existence of links stops at the first match, which
// is faster than counting them. The + of hasUndownloadedLink keeps SQLite from turning the test into
// a join: it then reads every record of the library first, which takes ten times as long when the
// records of some actors are counted.
const (
	hasActiveLink       = `EXISTS (` + linkOfRecord + `)`
	hasCompletedLink    = `EXISTS (` + linkOfRecord + ` AND ` + linkCompleted + `)`
	hasUndownloadedLink = `+EXISTS (` + linkOfRecord + ` AND NOT ` + linkCompleted + `)`
)

var downloadedConditions = map[string]string{
	domain.DownloadedAll:     hasActiveLink + ` AND NOT ` + hasUndownloadedLink,
	domain.DownloadedPartial: hasCompletedLink + ` AND ` + hasUndownloadedLink,
	domain.DownloadedNone:    hasActiveLink + ` AND NOT ` + hasCompletedLink,
	domain.DownloadedUnknown: `NOT ` + hasActiveLink,
}

// Conditions on a record rg that take one argument.
const (
	hasActorID = `EXISTS (SELECT 1 FROM record_group_actors rga WHERE rga.record_group_id = rg.id AND rga.actor_id = ?)`

	hasActorName = `EXISTS (
		SELECT 1 FROM record_group_actors rga JOIN actors a ON a.id = rga.actor_id
		WHERE rga.record_group_id = rg.id AND a.name_normalized LIKE ?
	)`

	hasSourceID = `EXISTS (SELECT 1 FROM record_group_sources rgs WHERE rgs.record_group_id = rg.id AND rgs.source_id = ?)`

	hasSourceName = `EXISTS (
		SELECT 1 FROM record_group_sources rgs JOIN sources s ON s.id = rgs.source_id
		WHERE rgs.record_group_id = rg.id AND s.name_normalized LIKE ?
	)`
)

// hasTitle matches the same argument three times.
const hasTitle = `(
	lower(rg.title) LIKE ? OR lower(rg.upload_title) LIKE ? OR lower(COALESCE(rg.duplicate_search_raw, '')) LIKE ?
)`

// containing returns the LIKE pattern for text anywhere in a normalized name. The wildcards % and
// _ keep their meaning.
func containing(text string) string {
	return "%" + domain.NormalizeSearchText(text) + "%"
}

// RecordFilter selects records. Zero values do not filter.
type RecordFilter struct {
	RecordID         *int64
	Title            string // Part of the title, upload title, or duplicate search text.
	Actor            string // Part of the actor name.
	ActorID          *int64
	Source           string // Part of the source name.
	DateFrom         string // First delivery date, in any form that domain.NormalizeDate accepts.
	DateTo           string // Last delivery date.
	Downloaded       string // A download label, such as domain.DownloadedPartial.
	FileType         string // Type of an active link, with or without a leading dot.
	OnlyUndownloaded bool   // Records with an active link that is not completed.
}

func (f *RecordFilter) where() (conditions, error) {
	var where conditions
	where.add(`rg.is_deleted = 0`)
	dateFrom, dateTo, err := normalizeDates(f.DateFrom, f.DateTo)
	if err != nil {
		return where, err
	}
	downloaded := domain.CaseFold(f.Downloaded)
	if _, ok := downloadedConditions[downloaded]; !ok && downloaded != "" {
		return where, &domain.ValidationError{Message: "Downloaded must be one of: all, partial, none, unknown."}
	}

	if f.RecordID != nil {
		if *f.RecordID < 1 {
			return where, &domain.ValidationError{Message: "Record id must be at least 1."}
		}
		where.add(`rg.id = ?`, *f.RecordID)
	}
	if f.Title != "" {
		pattern := containing(f.Title)
		where.add(hasTitle, pattern, pattern, pattern)
	}
	if f.ActorID != nil {
		if *f.ActorID < 1 {
			return where, invalidActorID()
		}
		where.add(hasActorID, *f.ActorID)
	}
	if f.Actor != "" {
		where.add(hasActorName, containing(f.Actor))
	}
	if f.Source != "" {
		where.add(hasSourceName, containing(f.Source))
	}
	if dateFrom != nil {
		where.add(`rg.delivery_date >= ?`, *dateFrom)
	}
	if dateTo != nil {
		where.add(`rg.delivery_date <= ?`, *dateTo)
	}
	if fileType := domain.NormalizeSearchText(f.FileType); fileType != "" {
		where.add(`EXISTS (`+linkOfRecord+` AND dl.file_type = ?)`, domain.WithLeadingDot(fileType))
	}
	if f.OnlyUndownloaded {
		where.add(hasUndownloadedLink)
	}
	if downloaded != "" {
		where.add(downloadedConditions[downloaded])
	}
	return where, nil
}

func normalizeDates(from, to string) (dateFrom, dateTo *string, err error) {
	if dateFrom, err = domain.NormalizeDate(from); err != nil {
		return nil, nil, err
	}
	dateTo, err = domain.NormalizeDate(to)
	return dateFrom, dateTo, err
}

const selectRecords = `
	SELECT rg.id, rg.source_key, rg.delivery_date, rg.entry_date, rg.actor_raw, rg.title, rg.source_name, rg.size_bytes,
		(SELECT COUNT(*) FROM download_links dl WHERE dl.record_group_id = rg.id AND dl.is_deleted = 0),
		(SELECT COUNT(*) FROM download_links dl WHERE dl.record_group_id = rg.id AND dl.is_deleted = 0 AND ` + linkCompleted + `)
	FROM record_groups rg
`

// listRecords returns one range of the matching records in an order.
func (r Reader) listRecords(ctx context.Context, where conditions, order string, limit, offset int64) ([]domain.RecordSummary, error) {
	records, err := selectAll(ctx, r, func(s *domain.RecordSummary) []any {
		return []any{
			&s.ID, &s.SourceKey, &s.DeliveryDate, &s.EntryDate, &s.Actor, &s.Title, &s.Source, &s.SizeBytes,
			&s.ActiveLinks, &s.CompletedLinks,
		}
	}, selectRecords+where.sql()+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(where.arguments, limit, offset)...)
	for i := range records {
		records[i].Downloaded = domain.DownloadLabel(records[i].ActiveLinks, records[i].CompletedLinks)
	}
	return records, err
}

// newestRecords returns the first matching records in the default order.
func (r Reader) newestRecords(ctx context.Context, where conditions, limit int64) ([]domain.RecordSummary, error) {
	limit, err := NormalizeLimit(limit)
	if err != nil {
		return nil, err
	}
	order, err := orderSQL(recordSorts, DefaultRecordSort)
	if err != nil {
		return nil, err
	}
	return r.listRecords(ctx, where, order, limit, 0)
}

// ListRecords returns one page of the matching records. sort is one of delivered_desc,
// delivered_asc, size_desc, size_asc, id_desc, id_asc, title_asc, and title_desc.
func (r Reader) ListRecords(ctx context.Context, filter RecordFilter, page, pageSize int64, sort string) (domain.RecordPage, error) {
	limit, offset, err := NormalizePage(page, pageSize)
	if err != nil {
		return domain.RecordPage{}, err
	}
	order, err := orderSQL(recordSorts, sort)
	if err != nil {
		return domain.RecordPage{}, err
	}
	where, err := filter.where()
	if err != nil {
		return domain.RecordPage{}, err
	}
	total, err := r.selectCount(ctx, `SELECT COUNT(*) FROM record_groups rg `+where.sql(), where.arguments...)
	if err != nil {
		return domain.RecordPage{}, err
	}
	records, err := r.listRecords(ctx, where, order, limit, offset)
	if err != nil {
		return domain.RecordPage{}, err
	}
	return domain.NewPage(records, page, limit, total), nil
}

// CountRecordsByStatus counts the matching records per download label. The status conditions of
// the filter, Downloaded and OnlyUndownloaded, do not apply.
func (r Reader) CountRecordsByStatus(ctx context.Context, filter RecordFilter) (domain.RecordStatusCounts, error) {
	filter.Downloaded, filter.OnlyUndownloaded = "", false
	where, err := filter.where()
	if err != nil {
		return domain.RecordStatusCounts{}, err
	}
	// Grouping the links of the matching records visits each link once. That is about three times
	// faster than two subqueries per record on a whole library, and no slower for a few records.
	counts, err := selectOne(ctx, r, func(c *domain.RecordStatusCounts) []any {
		return []any{&c.Total, &c.Unknown, &c.None, &c.Partial, &c.All}
	}, `
		SELECT COUNT(*),
			COALESCE(SUM(active = 0), 0),
			COALESCE(SUM(active > 0 AND completed = 0), 0),
			COALESCE(SUM(completed > 0 AND completed < active), 0),
			COALESCE(SUM(active > 0 AND completed = active), 0)
		FROM (
			SELECT COUNT(dl.id) AS active, COALESCE(SUM(`+linkCompleted+`), 0) AS completed
			FROM record_groups rg
			LEFT JOIN download_links dl ON dl.record_group_id = rg.id AND dl.is_deleted = 0
			`+where.sql()+`
			GROUP BY rg.id
		)
	`, where.arguments...)
	if err != nil {
		return domain.RecordStatusCounts{}, err
	}
	counts.Pending = counts.Partial + counts.None
	return *counts, nil
}

// SearchTitle returns the newest records whose title, upload title, or duplicate search text
// contains keyword.
func (r Reader) SearchTitle(ctx context.Context, keyword string, limit int64) ([]domain.RecordSummary, error) {
	pattern := containing(keyword)
	var where conditions
	where.add(`rg.is_deleted = 0`)
	where.add(hasTitle, pattern, pattern, pattern)
	return r.newestRecords(ctx, where, limit)
}

// SearchSource returns the newest records whose source name contains source.
func (r Reader) SearchSource(ctx context.Context, source string, limit int64) ([]domain.RecordSummary, error) {
	var where conditions
	where.add(`rg.is_deleted = 0`)
	where.add(hasSourceName, containing(source))
	return r.newestRecords(ctx, where, limit)
}

// SearchDate returns the newest records delivered from one date to another. Either may be empty,
// but not both.
func (r Reader) SearchDate(ctx context.Context, from, to string, limit int64) ([]domain.RecordSummary, error) {
	where, err := (&RecordFilter{DateFrom: from, DateTo: to}).where()
	if err != nil {
		return nil, err
	}
	if len(where.arguments) == 0 { // Both are empty or blank.
		return nil, &domain.ValidationError{Message: "search-date requires --from or --to."}
	}
	return r.newestRecords(ctx, where, limit)
}

// ListUndownloaded returns the newest records with an active link that is not completed. actor and
// source are parts of a name, and actorID an existing actor. Empty and nil values do not filter.
func (r Reader) ListUndownloaded(ctx context.Context, actor, source string, actorID *int64, limit int64) ([]domain.RecordSummary, error) {
	if actorID != nil {
		if err := r.RequireActor(ctx, *actorID); err != nil {
			return nil, err
		}
	}
	where, err := (&RecordFilter{Actor: actor, Source: source, ActorID: actorID, OnlyUndownloaded: true}).where()
	if err != nil {
		return nil, err
	}
	return r.newestRecords(ctx, where, limit)
}

// GetRecord returns a record with its active links. idOrKey is a record id, when it consists of
// digits, or a source key. A record that is missing or deleted is a NotFoundError.
func (r Reader) GetRecord(ctx context.Context, idOrKey string) (*domain.RecordDetail, error) {
	condition, argument := `rg.source_key = ?`, any(idOrKey)
	if idOrKey != "" && strings.Trim(idOrKey, "0123456789") == "" {
		// An id that does not fit is the largest one, which no record has.
		id, _ := strconv.ParseInt(idOrKey, 10, 64)
		condition, argument = `rg.id = ?`, id
	}
	record, err := selectOne(ctx, r, func(d *domain.RecordDetail) []any {
		return []any{
			&d.ID, &d.SourceKey, &d.Actor, &d.DeliveryDate, &d.EntryDate, &d.Title, &d.Source, &d.UploadTitle, &d.Note,
			&d.SizeBytes, &d.SizeRaw, &d.ActiveLinks, &d.CompletedLinks, &d.InactiveLinkCount,
		}
	}, `
		SELECT rg.id, rg.source_key, rg.actor_raw, rg.delivery_date, rg.entry_date, rg.title, rg.source_name,
			rg.upload_title, rg.note, rg.size_bytes, rg.size_raw,
			(SELECT COUNT(*) FROM download_links dl WHERE dl.record_group_id = rg.id AND dl.is_deleted = 0),
			(SELECT COUNT(*) FROM download_links dl WHERE dl.record_group_id = rg.id AND dl.is_deleted = 0 AND `+linkCompleted+`),
			(SELECT COUNT(*) FROM download_links dl WHERE dl.record_group_id = rg.id AND dl.is_deleted = 1)
		FROM record_groups rg
		WHERE rg.is_deleted = 0 AND `+condition+`
		ORDER BY rg.id
		LIMIT 1
	`, argument)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, &domain.NotFoundError{Message: "Record not found: " + idOrKey}
	}
	record.Downloaded = domain.DownloadLabel(record.ActiveLinks, record.CompletedLinks)
	record.Links, err = selectAll(ctx, r, func(l *domain.LinkSummary) []any {
		return []any{&l.ID, &l.LinkOrder, &l.MegaURL, &l.FileName, &l.FileType, &l.SizeBytes, &l.FormattedSize, &l.Status}
	}, `
		SELECT dl.id, dl.link_order, dl.mega_url, dl.file_name, dl.file_type, dl.size_bytes, dl.formatted_size,
			COALESCE((SELECT di.status FROM download_items di WHERE di.link_id = dl.id ORDER BY di.id DESC LIMIT 1), 'none')
		FROM download_links dl
		WHERE dl.record_group_id = ? AND dl.is_deleted = 0
		ORDER BY dl.link_order, dl.id
	`, record.ID)
	if err != nil {
		return nil, err
	}
	return record, nil
}

// Stats summarizes the library with its five newest imports and downloads.
func (r Reader) Stats(ctx context.Context) (domain.StatsResult, error) {
	stats, err := selectOne(ctx, r, func(s *domain.StatsResult) []any {
		return []any{&s.ActiveLinkCount, &s.InactiveLinkCount, &s.ActorCount, &s.SourceCount}
	}, `
		SELECT
			(SELECT COUNT(*) FROM download_links WHERE is_deleted = 0),
			(SELECT COUNT(*) FROM download_links WHERE is_deleted = 1),
			(SELECT COUNT(*) FROM actors),
			(SELECT COUNT(*) FROM sources)
	`)
	if err != nil {
		return domain.StatsResult{}, err
	}
	counts, err := r.CountRecordsByStatus(ctx, RecordFilter{})
	if err != nil {
		return domain.StatsResult{}, err
	}
	stats.TotalRecordGroups = counts.Total
	stats.DownloadedAll = counts.All
	stats.DownloadedPartial = counts.Partial
	stats.DownloadedNone = counts.None
	stats.DownloadedUnknown = counts.Unknown
	stats.RecentImports, err = selectAll(ctx, r, func(i *domain.ImportSummary) []any {
		return []any{&i.ID, &i.SourceFileName, &i.StartedAt, &i.Status, &i.TotalRows, &i.ErrorCount}
	}, `
		SELECT id, source_file_name, started_at, status, COALESCE(total_rows, 0), COALESCE(error_count, 0)
		FROM imports
		ORDER BY id DESC
		LIMIT 5
	`)
	if err != nil {
		return domain.StatsResult{}, err
	}
	stats.RecentDownloads, err = selectAll(ctx, r, func(d *domain.DownloadSummary) []any {
		return []any{&d.ID, &d.RecordGroupID, &d.RequestedAt, &d.Status, &d.SelectedBytes, &d.Message}
	}, `
		SELECT id, record_group_id, requested_at, status, selected_bytes, message
		FROM downloads
		ORDER BY id DESC
		LIMIT 5
	`)
	if err != nil {
		return domain.StatsResult{}, err
	}
	return *stats, nil
}

// normalizeIDs returns the positive ids in order without repeats.
func normalizeIDs(ids []int64) ([]any, error) {
	ids = slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return id < 1 })
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > MaxLimit {
		return nil, &domain.ValidationError{Message: fmt.Sprintf("At most %d ids are allowed.", MaxLimit)}
	}
	arguments := make([]any, len(ids))
	for i, id := range ids {
		arguments[i] = id
	}
	return arguments, nil
}
