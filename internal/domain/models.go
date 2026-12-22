package domain

import (
	"encoding/json/v2"
)

// The JSON names of these types are the API contract: they equal the field names of the Python
// dataclasses in recordtree/models.py, in the same order. A pointer is a value that can be null.

// LinkItem is one MEGA link of an imported row.
type LinkItem struct {
	LinkOrder     int64   `json:"link_order"`
	MegaURL       string  `json:"mega_url"`
	FileType      *string `json:"file_type"`
	SizeBytes     int64   `json:"size_bytes"`
	FormattedSize *string `json:"formatted_size"`
	// FileName is set when the export carries the full file name instead of only an extension.
	FileName *string `json:"file_name"`
}

// ImportRecord is one valid workbook row.
type ImportRecord struct {
	ActorRaw           string     `json:"actor_raw"`
	DeliveryDate       *string    `json:"delivery_date"`
	Title              string     `json:"title"`
	EntryDate          *string    `json:"entry_date"`
	Note               *string    `json:"note"`
	UploadTitle        string     `json:"upload_title"`
	DuplicateSearchRaw *string    `json:"duplicate_search_raw"`
	SourceName         string     `json:"source_name"` // May be empty; the record then has no platform.
	SizeRaw            *string    `json:"size_raw"`
	SizeBytes          *int64     `json:"size_bytes"`
	SourceRowNumber    *int64     `json:"source_row_number"`
	Links              []LinkItem `json:"links"`
}

// ImportStats counts what one import changed.
type ImportStats struct {
	TotalRows       int64 `json:"total_rows"`
	InsertedGroups  int64 `json:"inserted_groups"`
	UpdatedGroups   int64 `json:"updated_groups"`
	UnchangedGroups int64 `json:"unchanged_groups"`
	RemovedGroups   int64 `json:"removed_groups"`
	LinkSetsChanged int64 `json:"link_sets_changed"`
	InsertedLinks   int64 `json:"inserted_links"`
	RemovedLinks    int64 `json:"removed_links"`
	ErrorCount      int64 `json:"error_count"`
}

type ImportProgress struct {
	SourcePath    string `json:"source_path"`
	CompletedRows int64  `json:"completed_rows"`
	TotalRows     *int64 `json:"total_rows"`
	Phase         string `json:"phase"`
}

type ImportResult struct {
	ImportID     int64       `json:"import_id"`
	SourcePath   string      `json:"source_path"`
	Status       string      `json:"status"`
	Stats        ImportStats `json:"stats"`
	ErrorCSVPath *string     `json:"error_csv_path"`
	ExtraColumns []string    `json:"extra_columns"`
	Notes        *string     `json:"notes"`
}

type InitResult struct {
	ConfigPath    string `json:"config_path"`
	DatabasePath  string `json:"database_path"`
	DownloadsDir  string `json:"downloads_dir"`
	LogsDir       string `json:"logs_dir"`
	CacheDir      string `json:"cache_dir"`
	SchemaVersion string `json:"schema_version"`
}

// Page is one page of a list, with the size of the whole list.
type Page[T any] struct {
	Items      []T   `json:"items"`
	Page       int64 `json:"page"`
	PageSize   int64 `json:"page_size"`
	Total      int64 `json:"total"`
	TotalPages int64 `json:"total_pages"`
}

// NewPage returns the page and derives its page count. pageSize must be positive.
func NewPage[T any](items []T, page, pageSize, total int64) Page[T] {
	return Page[T]{
		Items:      items,
		Page:       page,
		PageSize:   pageSize,
		Total:      total,
		TotalPages: (total + pageSize - 1) / pageSize,
	}
}

type (
	SourcePage      = Page[SourceSummary]
	RecordPage      = Page[RecordSummary]
	ImportPage      = Page[ImportDetail]
	ImportErrorPage = Page[ImportErrorSummary]
	DownloadPage    = Page[DownloadDetail]
)

type ActorPage struct {
	Page[ActorSummary]
	// FavoriteTotal counts the favorites matching the name filter, shown on the favorites toggle.
	FavoriteTotal int64 `json:"favorite_total"`
}

type ActorSummary struct {
	ID                int64  `json:"id"`
	Name              string `json:"name"`
	RecordCount       int64  `json:"record_count"`
	UndownloadedCount int64  `json:"undownloaded_count"`
	IsFavorite        bool   `json:"is_favorite"`
}

type SourceSummary struct {
	ID                int64  `json:"id"`
	Name              string `json:"name"`
	RecordCount       int64  `json:"record_count"`
	UndownloadedCount int64  `json:"undownloaded_count"`
}

type RecordSummary struct {
	ID             int64   `json:"id"`
	SourceKey      string  `json:"source_key"`
	DeliveryDate   *string `json:"delivery_date"`
	EntryDate      *string `json:"entry_date"`
	Actor          string  `json:"actor"`
	Title          string  `json:"title"`
	Source         string  `json:"source"`
	SizeBytes      *int64  `json:"size_bytes"`
	ActiveLinks    int64   `json:"active_links"`
	CompletedLinks int64   `json:"completed_links"`
	Downloaded     string  `json:"downloaded"`
}

// RecordStatusCounts counts records per download label. Pending is Partial plus None.
type RecordStatusCounts struct {
	Total   int64 `json:"total"`
	All     int64 `json:"all"`
	Partial int64 `json:"partial"`
	None    int64 `json:"none"`
	Unknown int64 `json:"unknown"`
	Pending int64 `json:"pending"`
}

type LinkSummary struct {
	ID            int64   `json:"id"`
	LinkOrder     int64   `json:"link_order"`
	MegaURL       string  `json:"mega_url"`
	FileName      *string `json:"file_name"`
	FileType      *string `json:"file_type"`
	SizeBytes     int64   `json:"size_bytes"`
	FormattedSize *string `json:"formatted_size"`
	Status        string  `json:"status"` // Status of the newest download item, or "none".
}

type RecordDetail struct {
	ID                int64         `json:"id"`
	SourceKey         string        `json:"source_key"`
	Actor             string        `json:"actor"`
	DeliveryDate      *string       `json:"delivery_date"`
	EntryDate         *string       `json:"entry_date"`
	Title             string        `json:"title"`
	Source            string        `json:"source"`
	UploadTitle       string        `json:"upload_title"`
	Note              *string       `json:"note"`
	SizeBytes         *int64        `json:"size_bytes"`
	SizeRaw           *string       `json:"size_raw"`
	ActiveLinks       int64         `json:"active_links"`
	CompletedLinks    int64         `json:"completed_links"`
	Downloaded        string        `json:"downloaded"`
	Links             []LinkSummary `json:"links"`
	InactiveLinkCount int64         `json:"inactive_link_count"`
}

type ImportSummary struct {
	ID             int64  `json:"id"`
	SourceFileName string `json:"source_file_name"`
	StartedAt      string `json:"started_at"`
	Status         string `json:"status"`
	TotalRows      int64  `json:"total_rows"`
	ErrorCount     int64  `json:"error_count"`
}

type ImportDetail struct {
	ID              int64   `json:"id"`
	SourcePath      string  `json:"source_path"`
	SourceFileName  string  `json:"source_file_name"`
	SourceFileSize  *int64  `json:"source_file_size"`
	StartedAt       string  `json:"started_at"`
	FinishedAt      *string `json:"finished_at"`
	Status          string  `json:"status"`
	TotalRows       int64   `json:"total_rows"`
	InsertedGroups  int64   `json:"inserted_groups"`
	UpdatedGroups   int64   `json:"updated_groups"`
	UnchangedGroups int64   `json:"unchanged_groups"`
	RemovedGroups   int64   `json:"removed_groups"`
	LinkSetsChanged int64   `json:"link_sets_changed"`
	InsertedLinks   int64   `json:"inserted_links"`
	RemovedLinks    int64   `json:"removed_links"`
	ErrorCount      int64   `json:"error_count"`
	Notes           *string `json:"notes"`
}

type ImportErrorSummary struct {
	ID        int64   `json:"id"`
	ImportID  int64   `json:"import_id"`
	RowNumber *int64  `json:"row_number"`
	SourceKey *string `json:"source_key"`
	ErrorType string  `json:"error_type"`
	Message   string  `json:"message"`
	RawValue  *string `json:"raw_value"`
	CreatedAt string  `json:"created_at"`
}

type DownloadSummary struct {
	ID            int64   `json:"id"`
	RecordGroupID int64   `json:"record_group_id"`
	RequestedAt   string  `json:"requested_at"`
	Status        string  `json:"status"`
	SelectedBytes int64   `json:"selected_bytes"`
	Message       *string `json:"message"`
}

type DownloadDetail struct {
	ID              int64   `json:"id"`
	RecordGroupID   int64   `json:"record_group_id"`
	RecordTitle     string  `json:"record_title"`
	Actor           string  `json:"actor"`
	Source          string  `json:"source"`
	RequestedAt     string  `json:"requested_at"`
	OutputDir       string  `json:"output_dir"`
	SelectedBytes   int64   `json:"selected_bytes"`
	FreeBytesBefore *int64  `json:"free_bytes_before"`
	Status          string  `json:"status"`
	MegaExitCode    *int64  `json:"mega_exit_code"`
	Message         *string `json:"message"`
	RequestJSON     *string `json:"request_json"`
	LogPath         *string `json:"log_path"`
	ItemCount       int64   `json:"item_count"`
	CompletedCount  int64   `json:"completed_count"`
	FailedCount     int64   `json:"failed_count"`
}

type DownloadItemDetail struct {
	ID            int64   `json:"id"`
	DownloadID    int64   `json:"download_id"`
	LinkID        int64   `json:"link_id"`
	LinkOrder     int64   `json:"link_order"`
	MegaURL       string  `json:"mega_url"`
	FileName      *string `json:"file_name"`
	FileType      *string `json:"file_type"`
	SizeBytes     int64   `json:"size_bytes"`
	FormattedSize *string `json:"formatted_size"`
	Status        string  `json:"status"`
	StartedAt     *string `json:"started_at"`
	FinishedAt    *string `json:"finished_at"`
	MegaExitCode  *int64  `json:"mega_exit_code"`
	Message       *string `json:"message"`
}

type StatsResult struct {
	TotalRecordGroups int64             `json:"total_record_groups"`
	ActiveLinkCount   int64             `json:"active_link_count"`
	InactiveLinkCount int64             `json:"inactive_link_count"`
	ActorCount        int64             `json:"actor_count"`
	SourceCount       int64             `json:"source_count"`
	DownloadedAll     int64             `json:"downloaded_all"`
	DownloadedPartial int64             `json:"downloaded_partial"`
	DownloadedNone    int64             `json:"downloaded_none"`
	DownloadedUnknown int64             `json:"downloaded_unknown"`
	RecentImports     []ImportSummary   `json:"recent_imports"`
	RecentDownloads   []DownloadSummary `json:"recent_downloads"`
}

type BackupSummary struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	CreatedAt string `json:"created_at"`
}

type MaintenanceSummary struct {
	Stats             StatsResult     `json:"stats"`
	Checks            []DoctorCheck   `json:"checks"`
	OK                bool            `json:"ok"`
	DatabasePath      string          `json:"database_path"`
	DatabaseSizeBytes *int64          `json:"database_size_bytes"`
	BackupDir         string          `json:"backup_dir"`
	LatestBackup      *BackupSummary  `json:"latest_backup"`
	Backups           []BackupSummary `json:"backups"`
}

type MaintenanceActionResult struct {
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

type IntegrityResult struct {
	OK                   bool          `json:"ok"`
	QuickCheck           string        `json:"quick_check"`
	ForeignKeyViolations int64         `json:"foreign_key_violations"`
	Checks               []DoctorCheck `json:"checks"`
}

type OrphanReport struct {
	OK                           bool  `json:"ok"`
	ActorsWithoutRecords         int64 `json:"actors_without_records"`
	SourcesWithoutRecords        int64 `json:"sources_without_records"`
	RecordActorOrphans           int64 `json:"record_actor_orphans"`
	RecordSourceOrphans          int64 `json:"record_source_orphans"`
	LinksWithoutRecord           int64 `json:"links_without_record"`
	DownloadsWithoutRecord       int64 `json:"downloads_without_record"`
	DownloadItemsWithoutDownload int64 `json:"download_items_without_download"`
	DownloadItemsWithoutLink     int64 `json:"download_items_without_link"`
}

type DownloadLink struct {
	ID            int64   `json:"id"`
	LinkOrder     int64   `json:"link_order"`
	MegaURL       string  `json:"mega_url"`
	FileName      *string `json:"file_name"`
	FileType      *string `json:"file_type"`
	SizeBytes     int64   `json:"size_bytes"`
	FormattedSize *string `json:"formatted_size"`
}

// DownloadPlan is what one download would transfer and the space it needs.
type DownloadPlan struct {
	RecordGroupID   int64          `json:"record_group_id"`
	OutputDir       string         `json:"output_dir"`
	Actor           string         `json:"actor"`
	Title           string         `json:"title"`
	SelectedLinks   []DownloadLink `json:"selected_links"`
	SelectedBytes   int64          `json:"selected_bytes"`
	MarginBytes     int64          `json:"margin_bytes"`
	RequiredBytes   int64          `json:"required_bytes"`
	FreeBytesBefore *int64         `json:"free_bytes_before"`
	IncludePar2     bool           `json:"include_par2"`
	TypeFilter      TypeFilter     `json:"type_filter"`
}

// TypeFilter is a sorted set of file types with leading dots. Nil means no filter.
type TypeFilter []string

// MarshalJSON writes no filter as null, where a plain nil slice would become [].
func (f TypeFilter) MarshalJSON() ([]byte, error) {
	if f == nil {
		return []byte("null"), nil
	}
	return json.Marshal([]string(f))
}

type MegaCommandResult struct {
	ExitCode int64  `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

type MegaLoginStatus struct {
	LoggedIn bool   `json:"logged_in"`
	ExitCode int64  `json:"exit_code"`
	Message  string `json:"message"`
}

type MegaCommandStatus struct {
	Configured string  `json:"configured"`
	Resolved   *string `json:"resolved"`
	Available  bool    `json:"available"`
	Message    string  `json:"message"`
}

type MegaAccountStatus struct {
	Login          MegaLoginStatus   `json:"login"`
	MegaGet        MegaCommandStatus `json:"mega_get"`
	MegaWhoami     MegaCommandStatus `json:"mega_whoami"`
	MegaLogin      MegaCommandStatus `json:"mega_login"`
	MegaLogout     MegaCommandStatus `json:"mega_logout"`
	HomeDir        string            `json:"home_dir"`
	PersistenceDir string            `json:"persistence_dir"`
}

// DoctorCheck is one diagnostic. Status is "pass", "warn", or "fail".
type DoctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type DoctorResult struct {
	Checks []DoctorCheck `json:"checks"`
}

// OK reports whether every check passed or only warned.
func (r DoctorResult) OK() bool {
	for _, check := range r.Checks {
		if check.Status != "pass" && check.Status != "warn" {
			return false
		}
	}
	return true
}

type DownloadExecutionResult struct {
	DownloadID    int64   `json:"download_id"`
	RecordGroupID int64   `json:"record_group_id"`
	Status        string  `json:"status"`
	Completed     int64   `json:"completed"`
	Failed        int64   `json:"failed"`
	OutputDir     string  `json:"output_dir"`
	Message       *string `json:"message"`
}

type ActorDownloadResult struct {
	ActorID       int64                     `json:"actor_id"`
	SelectedCount int64                     `json:"selected_count"`
	Results       []DownloadExecutionResult `json:"results"`
	Message       *string                   `json:"message"`
}
