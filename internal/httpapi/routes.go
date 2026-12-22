package httpapi

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/yexca/recordtree/internal/app"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/jobs"
)

const (
	defaultPage   = 1
	defaultErrors = 100 // Page size of import errors.
)

func (s *server) addRoutes() {
	s.mux.HandleFunc("/", s.everythingElse)
	s.act("GET /api/health", func(context.Context) (any, error) { return map[string]string{"status": "ok"}, nil })
	s.act("POST /api/init", func(ctx context.Context) (any, error) { return s.app.Init(ctx) })
	s.act("GET /api/doctor", func(ctx context.Context) (any, error) { return s.app.Doctor(ctx) })
	s.act("GET /api/stats", func(ctx context.Context) (any, error) { return s.app.Stats(ctx) })
	s.addImportRoutes()
	s.addDownloadRoutes()
	s.addJobRoutes()
	s.addSettingsRoutes()
	s.addMaintenanceRoutes()
	s.addActorRoutes()
	s.addPlatformRoutes()
	s.addRecordRoutes()
}

// page reads the page number and the page size.
func page(in *input, defaultSize int64) (number, size int64) {
	return withDefault(in.query, "page", integer, defaultPage), withDefault(in.query, "page_size", integer, defaultSize)
}

func limit(in *input) int64 { return withDefault(in.query, "limit", integer, app.DefaultLimit) }

func (s *server) addImportRoutes() {
	s.mux.HandleFunc("POST /api/imports", s.createImport)
	s.handle("GET /api/imports", func(in *input) action {
		number, size := page(in, app.DefaultLimit)
		status := withDefault(in.query, "status", text, "")
		return func(ctx context.Context) (any, error) { return s.app.ListImports(ctx, status, number, size) }
	})
	s.handle("GET /api/imports/{import_id}", func(in *input) action {
		id := required(in.path, "import_id", integer)
		return func(ctx context.Context) (any, error) { return s.app.GetImport(ctx, id) }
	})
	s.handle("GET /api/imports/{import_id}/errors", func(in *input) action {
		id := required(in.path, "import_id", integer)
		number, size := page(in, defaultErrors)
		return func(ctx context.Context) (any, error) { return s.app.ListImportErrors(ctx, id, number, size) }
	})
}

func (s *server) addDownloadRoutes() {
	s.handle("GET /api/downloads", func(in *input) action {
		number, size := page(in, app.DefaultLimit)
		filter := app.DownloadFilter{
			Status:   withDefault(in.query, "status", text, ""),
			RecordID: optional(in.query, "record_id", integer),
		}
		return func(ctx context.Context) (any, error) { return s.app.ListDownloads(ctx, filter, number, size) }
	})
	s.handle("POST /api/downloads", func(in *input) action {
		body := in.body()
		request := downloadRequest(body, required(body, "record_id_or_key", text))
		return func(context.Context) (any, error) {
			if err := s.applyDownloadLimit(); err != nil {
				return nil, err
			}
			return s.startDownload(request)
		}
	})
	s.handle("POST /api/downloads/actor", func(in *input) action {
		body := in.body()
		request := app.ActorDownloadRequest{
			ActorID:     required(body, "actor_id", integer),
			Count:       withDefault(body, "count", integer, app.DefaultActorCount),
			IncludePar2: withDefault(body, "include_par2", boolean, false),
			Types:       optional(body, "types", fileTypes),
			Output:      outputFolder(body),
		}
		return func(context.Context) (any, error) {
			if err := s.applyDownloadLimit(); err != nil {
				return nil, err
			}
			return s.startActorDownload(request)
		}
	})
	s.handle("POST /api/downloads/{download_id}/resume", func(in *input) action {
		id := required(in.path, "download_id", integer)
		return func(ctx context.Context) (any, error) {
			if err := s.applyDownloadLimit(); err != nil {
				return nil, err
			}
			request, err := s.app.ResumeRequest(ctx, id)
			if err != nil {
				return nil, err
			}
			return s.startDownload(request)
		}
	})
	s.handle("GET /api/downloads/{download_id}", func(in *input) action {
		id := required(in.path, "download_id", integer)
		return func(ctx context.Context) (any, error) { return s.app.GetDownload(ctx, id) }
	})
	s.handle("GET /api/downloads/{download_id}/items", func(in *input) action {
		id := required(in.path, "download_id", integer)
		return func(ctx context.Context) (any, error) { return s.app.ListDownloadItems(ctx, id) }
	})
	s.handle("GET /api/downloads/{download_id}/log", func(in *input) action {
		id := required(in.path, "download_id", integer)
		return func(ctx context.Context) (any, error) {
			log, err := s.app.DownloadLog(ctx, id)
			return map[string]string{"text": log}, err
		}
	})
}

// downloadRequest reads what to download of a record.
func downloadRequest(body parameters, record string) app.DownloadRequest {
	request := app.DownloadRequest{
		Record:           record,
		IncludePar2:      withDefault(body, "include_par2", boolean, false),
		Types:            optional(body, "types", fileTypes),
		Output:           outputFolder(body),
		OnlyUndownloaded: withDefault(body, "only_undownloaded", boolean, false),
	}
	if links := optional(body, "link_ids", integers); links != nil {
		request.LinkIDs = *links
	}
	return request
}

// outputFolder reads the folder to download into. A blank one counts as none.
func outputFolder(body parameters) string {
	folder := optional(body, "output", text)
	if folder == nil || domain.Strip(*folder) == "" {
		return ""
	}
	return *folder
}

func (s *server) addJobRoutes() {
	s.handle("GET /api/jobs", func(in *input) action {
		filter := jobs.Filter{
			Kind:   jobs.Kind(withDefault(in.query, "kind", jobKind, "")),
			Active: optional(in.query, "active", boolean),
		}
		return func(context.Context) (any, error) { return s.jobs.List(filter), nil }
	})
	s.handle("GET /api/jobs/{job_id}", func(in *input) action {
		id := in.request.PathValue("job_id")
		return func(context.Context) (any, error) { return s.jobs.Get(id) }
	})
	s.mux.HandleFunc("GET /api/jobs/{job_id}/events", s.streamEvents)
	s.handle("POST /api/jobs/{job_id}/allow-removal", func(in *input) action {
		id := in.request.PathValue("job_id")
		return func(context.Context) (any, error) { return s.allowRemoval(id) }
	})
}

func (s *server) addSettingsRoutes() {
	s.act("GET /api/settings", func(context.Context) (any, error) { return s.app.Settings() })
	s.handle("PUT /api/settings", func(in *input) action {
		download := in.body().object("download")
		changed := app.DownloadSettings{
			MaxConcurrentDownloads: withDefault(download, "max_concurrent_downloads", concurrency, app.DefaultConcurrency),
			FolderTemplate:         required(download, "folder_template", text),
			SafetyMarginPercent:    required(download, "safety_margin_percent", integer),
			MinimumFreeSpaceMB:     required(download, "minimum_free_space_mb", integer),
			IncludePar2ByDefault:   required(download, "include_par2_by_default", boolean),
		}
		return func(context.Context) (any, error) {
			settings, err := s.app.UpdateDownloadSettings(changed)
			if err != nil {
				return nil, err
			}
			return settings, s.jobs.SetMaxDownloads(settings.Download.MaxConcurrentDownloads)
		}
	})
	s.act("GET /api/mega/status", func(ctx context.Context) (any, error) { return s.app.MegaStatus(ctx) })
	s.handle("POST /api/mega/login", func(in *input) action {
		body := in.body()
		email, password := required(body, "email", text), required(body, "password", text)
		code := optional(body, "auth_code", text)
		if code == nil {
			code = new("")
		}
		return func(ctx context.Context) (any, error) { return s.app.MegaLogin(ctx, email, password, *code) }
	})
	s.act("POST /api/mega/logout", func(ctx context.Context) (any, error) { return s.app.MegaLogout(ctx) })
}

func (s *server) addMaintenanceRoutes() {
	s.act("GET /api/maintenance/summary", func(ctx context.Context) (any, error) { return s.app.MaintenanceSummary(ctx) })
	s.act("POST /api/maintenance/backup", func(ctx context.Context) (any, error) { return s.app.Backup(ctx) })
	s.act("GET /api/maintenance/backups", func(context.Context) (any, error) { return s.app.ListBackups() })
	s.mux.HandleFunc("GET /api/maintenance/backups/{filename}", s.downloadBackup)
	s.act("POST /api/maintenance/integrity-check", func(ctx context.Context) (any, error) { return s.app.CheckIntegrity(ctx) })
	s.act("GET /api/maintenance/orphans", func(ctx context.Context) (any, error) { return s.app.CountOrphans(ctx) })
	s.act("POST /api/maintenance/analyze", func(ctx context.Context) (any, error) { return s.app.Analyze(ctx) })
	s.act("POST /api/maintenance/vacuum", func(ctx context.Context) (any, error) { return s.app.Vacuum(ctx) })
}

func (s *server) addActorRoutes() {
	s.handle("GET /api/actors", func(in *input) action {
		name, limit := withDefault(in.query, "query", text, ""), limit(in)
		return func(ctx context.Context) (any, error) { return s.app.SearchActors(ctx, name, limit) }
	})
	s.handle("GET /api/actors/page", func(in *input) action {
		number, size := page(in, app.DefaultLimit)
		actors := app.ActorQuery{
			Name:           withDefault(in.query, "query", text, ""),
			Sort:           withDefault(in.query, "sort", text, app.DefaultActorSort),
			FavoritesOnly:  withDefault(in.query, "favorites_only", boolean, false),
			FavoritesFirst: withDefault(in.query, "favorites_first", boolean, false),
		}
		return func(ctx context.Context) (any, error) { return s.app.ListActors(ctx, actors, number, size) }
	})
	s.handle("GET /api/actors/undownloaded-counts", func(in *input) action {
		return s.countUndownloaded(in, s.app.CountActorUndownloaded)
	})
	s.handle("GET /api/actors/{actor_id}", func(in *input) action {
		id := required(in.path, "actor_id", integer)
		return func(ctx context.Context) (any, error) { return s.app.GetActor(ctx, id) }
	})
	setFavorite := func(favorite bool) func(in *input) action {
		return func(in *input) action {
			id := required(in.path, "actor_id", integer)
			return func(ctx context.Context) (any, error) { return s.app.SetActorFavorite(ctx, id, favorite) }
		}
	}
	s.handle("PUT /api/actors/{actor_id}/favorite", setFavorite(true))
	s.handle("DELETE /api/actors/{actor_id}/favorite", setFavorite(false))
	s.handle("GET /api/actors/{actor_id}/records", func(in *input) action {
		id, limit := required(in.path, "actor_id", integer), limit(in)
		return func(ctx context.Context) (any, error) { return s.app.ListActorRecords(ctx, id, limit) }
	})
}

func (s *server) countUndownloaded(in *input, count func(context.Context, []int64) (map[int64]int64, error)) action {
	list := withDefault(in.query, "ids", text, "")
	return func(ctx context.Context) (any, error) {
		ids, err := parseIDs(list)
		if err != nil {
			return nil, err
		}
		return count(ctx, ids)
	}
}

var digits = regexp.MustCompile(`^[0-9]+$`)

// parseIDs reads a comma-separated list of ids. Empty parts do not count.
func parseIDs(list string) ([]int64, error) {
	var ids []int64
	for part := range strings.SplitSeq(list, ",") {
		if part = domain.Strip(part); part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || !digits.MatchString(part) {
			return nil, &domain.ValidationError{Message: "ids must be a comma-separated list of positive integers."}
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (s *server) addPlatformRoutes() {
	s.handle("GET /api/platforms", func(in *input) action {
		name, limit := withDefault(in.query, "query", text, ""), limit(in)
		return func(ctx context.Context) (any, error) { return s.app.SearchPlatforms(ctx, name, limit) }
	})
	s.handle("GET /api/platforms/page", func(in *input) action {
		number, size := page(in, app.DefaultLimit)
		name := withDefault(in.query, "query", text, "")
		return func(ctx context.Context) (any, error) { return s.app.ListPlatforms(ctx, name, number, size) }
	})
	s.handle("GET /api/platforms/undownloaded-counts", func(in *input) action {
		return s.countUndownloaded(in, s.app.CountPlatformUndownloaded)
	})
	s.handle("GET /api/platforms/{source_id}", func(in *input) action {
		id := required(in.path, "source_id", integer)
		return func(ctx context.Context) (any, error) { return s.app.GetPlatform(ctx, id) }
	})
	s.handle("GET /api/platforms/{source_id}/records", func(in *input) action {
		id, limit := required(in.path, "source_id", integer), limit(in)
		return func(ctx context.Context) (any, error) { return s.app.ListPlatformRecords(ctx, id, limit) }
	})
}

func (s *server) addRecordRoutes() {
	s.handle("GET /api/records", func(in *input) action {
		number, size := page(in, app.DefaultLimit)
		filter := recordFilter(in)
		filter.Downloaded = withDefault(in.query, "downloaded", text, "")
		filter.OnlyUndownloaded = withDefault(in.query, "only_undownloaded", boolean, false)
		sort := withDefault(in.query, "sort", text, app.DefaultRecordSort)
		return func(ctx context.Context) (any, error) { return s.app.ListRecords(ctx, filter, number, size, sort) }
	})
	s.handle("GET /api/records/status-counts", func(in *input) action {
		filter := recordFilter(in)
		return func(ctx context.Context) (any, error) { return s.app.CountRecordsByStatus(ctx, filter) }
	})
	s.handle("GET /api/records/search/title", func(in *input) action {
		keyword, limit := withDefault(in.query, "query", text, ""), limit(in)
		return func(ctx context.Context) (any, error) { return s.app.SearchTitle(ctx, keyword, limit) }
	})
	s.handle("GET /api/records/search/source", func(in *input) action {
		source, limit := withDefault(in.query, "query", text, ""), limit(in)
		return func(ctx context.Context) (any, error) { return s.app.SearchSource(ctx, source, limit) }
	})
	s.handle("GET /api/records/search/date", func(in *input) action {
		from, to := withDefault(in.query, "from", text, ""), withDefault(in.query, "to", text, "")
		limit := limit(in)
		return func(ctx context.Context) (any, error) { return s.app.SearchDate(ctx, from, to, limit) }
	})
	s.handle("GET /api/records/undownloaded", func(in *input) action {
		actor, source := withDefault(in.query, "actor", text, ""), withDefault(in.query, "source", text, "")
		actorID, limit := optional(in.query, "actor_id", integer), limit(in)
		return func(ctx context.Context) (any, error) {
			return s.app.ListUndownloaded(ctx, actor, source, actorID, limit)
		}
	})
	s.handle("GET /api/records/{record_id_or_key}", func(in *input) action {
		record := in.request.PathValue("record_id_or_key")
		return func(ctx context.Context) (any, error) { return s.app.GetRecord(ctx, record) }
	})
	s.handle("POST /api/records/{record_id_or_key}/download-plan", func(in *input) action {
		request := downloadRequest(in.body(), in.request.PathValue("record_id_or_key"))
		return func(ctx context.Context) (any, error) { return s.app.PlanDownload(ctx, request) }
	})
}

// recordFilter reads the filters that the record list and its status counts share.
func recordFilter(in *input) app.RecordFilter {
	return app.RecordFilter{
		RecordID: optional(in.query, "record_id", integer),
		Title:    withDefault(in.query, "title", text, ""),
		Actor:    withDefault(in.query, "actor", text, ""),
		ActorID:  optional(in.query, "actor_id", integer),
		Source:   withDefault(in.query, "source", text, ""),
		DateFrom: withDefault(in.query, "date_from", text, ""),
		DateTo:   withDefault(in.query, "date_to", text, ""),
		FileType: withDefault(in.query, "file_type", text, ""),
	}
}
