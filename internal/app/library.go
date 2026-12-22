package app

import (
	"context"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/store"
)

// What the callers of App ask for.
type (
	RecordFilter   = store.RecordFilter
	ActorQuery     = store.ActorQuery
	DownloadFilter = store.DownloadFilter
)

// The values that apply when the user chooses none.
const (
	DefaultLimit      = store.DefaultLimit
	DefaultRecordSort = store.DefaultRecordSort
	DefaultActorSort  = store.DefaultActorSort
)

// query runs a query on the existing library.
func query[T any](ctx context.Context, a *App, run func(library store.Reader) (T, error)) (T, error) {
	library, err := a.library(ctx)
	if err != nil {
		var none T
		return none, err
	}
	return run(library.db.Reader)
}

// Stats summarizes the library with its newest imports and downloads.
func (a *App) Stats(ctx context.Context) (domain.StatsResult, error) {
	return query(ctx, a, func(l store.Reader) (domain.StatsResult, error) { return l.Stats(ctx) })
}

// SearchActors returns the actors with records whose name contains name.
func (a *App) SearchActors(ctx context.Context, name string, limit int64) ([]domain.ActorSummary, error) {
	return query(ctx, a, func(l store.Reader) ([]domain.ActorSummary, error) { return l.SearchActors(ctx, name, limit) })
}

// ListActors returns one page of actors.
func (a *App) ListActors(ctx context.Context, actors ActorQuery, page, pageSize int64) (domain.ActorPage, error) {
	return query(ctx, a, func(l store.Reader) (domain.ActorPage, error) { return l.ListActors(ctx, actors, page, pageSize) })
}

// CountActorUndownloaded returns the number of records with links left to download for each id.
func (a *App) CountActorUndownloaded(ctx context.Context, ids []int64) (map[int64]int64, error) {
	return query(ctx, a, func(l store.Reader) (map[int64]int64, error) { return l.CountActorUndownloaded(ctx, ids) })
}

// GetActor returns one actor.
func (a *App) GetActor(ctx context.Context, id int64) (*domain.ActorSummary, error) {
	return query(ctx, a, func(l store.Reader) (*domain.ActorSummary, error) { return l.GetActor(ctx, id) })
}

// SetActorFavorite marks an actor as a favorite or not and returns the actor.
func (a *App) SetActorFavorite(ctx context.Context, id int64, favorite bool) (actor *domain.ActorSummary, err error) {
	library, err := a.library(ctx)
	if err != nil {
		return nil, err
	}
	err = library.db.Write(ctx, func(tx *store.Tx) error {
		if err := tx.RequireActor(ctx, id); err != nil {
			return err
		}
		if err := tx.SetActorFavorite(ctx, id, favorite); err != nil {
			return err
		}
		actor, err = tx.GetActor(ctx, id)
		return err
	})
	return actor, err
}

// ListActorRecords returns the newest records of an actor.
func (a *App) ListActorRecords(ctx context.Context, id, limit int64) ([]domain.RecordSummary, error) {
	return query(ctx, a, func(l store.Reader) ([]domain.RecordSummary, error) { return l.ListActorRecords(ctx, id, limit) })
}

// SearchPlatforms returns the platforms with records whose name contains name.
func (a *App) SearchPlatforms(ctx context.Context, name string, limit int64) ([]domain.SourceSummary, error) {
	return query(ctx, a, func(l store.Reader) ([]domain.SourceSummary, error) { return l.SearchPlatforms(ctx, name, limit) })
}

// ListPlatforms returns one page of platforms.
func (a *App) ListPlatforms(ctx context.Context, name string, page, pageSize int64) (domain.SourcePage, error) {
	return query(ctx, a, func(l store.Reader) (domain.SourcePage, error) { return l.ListPlatforms(ctx, name, page, pageSize) })
}

// CountPlatformUndownloaded is CountActorUndownloaded for platforms.
func (a *App) CountPlatformUndownloaded(ctx context.Context, ids []int64) (map[int64]int64, error) {
	return query(ctx, a, func(l store.Reader) (map[int64]int64, error) { return l.CountPlatformUndownloaded(ctx, ids) })
}

// GetPlatform returns one platform.
func (a *App) GetPlatform(ctx context.Context, id int64) (*domain.SourceSummary, error) {
	return query(ctx, a, func(l store.Reader) (*domain.SourceSummary, error) { return l.GetPlatform(ctx, id) })
}

// ListPlatformRecords returns the newest records of a platform.
func (a *App) ListPlatformRecords(ctx context.Context, id, limit int64) ([]domain.RecordSummary, error) {
	return query(ctx, a, func(l store.Reader) ([]domain.RecordSummary, error) { return l.ListPlatformRecords(ctx, id, limit) })
}

// ListRecords returns one page of the matching records.
func (a *App) ListRecords(ctx context.Context, filter RecordFilter, page, pageSize int64, sort string) (domain.RecordPage, error) {
	return query(ctx, a, func(l store.Reader) (domain.RecordPage, error) {
		return l.ListRecords(ctx, filter, page, pageSize, sort)
	})
}

// CountRecordsByStatus counts the matching records per download label.
func (a *App) CountRecordsByStatus(ctx context.Context, filter RecordFilter) (domain.RecordStatusCounts, error) {
	return query(ctx, a, func(l store.Reader) (domain.RecordStatusCounts, error) { return l.CountRecordsByStatus(ctx, filter) })
}

// SearchTitle returns the newest records with keyword in a title.
func (a *App) SearchTitle(ctx context.Context, keyword string, limit int64) ([]domain.RecordSummary, error) {
	return query(ctx, a, func(l store.Reader) ([]domain.RecordSummary, error) { return l.SearchTitle(ctx, keyword, limit) })
}

// SearchSource returns the newest records whose source name contains source.
func (a *App) SearchSource(ctx context.Context, source string, limit int64) ([]domain.RecordSummary, error) {
	return query(ctx, a, func(l store.Reader) ([]domain.RecordSummary, error) { return l.SearchSource(ctx, source, limit) })
}

// SearchDate returns the newest records delivered from one date to another.
func (a *App) SearchDate(ctx context.Context, from, to string, limit int64) ([]domain.RecordSummary, error) {
	return query(ctx, a, func(l store.Reader) ([]domain.RecordSummary, error) { return l.SearchDate(ctx, from, to, limit) })
}

// ListUndownloaded returns the newest records with links left to download.
func (a *App) ListUndownloaded(ctx context.Context, actor, source string, actorID *int64, limit int64) ([]domain.RecordSummary, error) {
	return query(ctx, a, func(l store.Reader) ([]domain.RecordSummary, error) {
		return l.ListUndownloaded(ctx, actor, source, actorID, limit)
	})
}

// GetRecord returns a record, found by its id or source key, with its links.
func (a *App) GetRecord(ctx context.Context, idOrKey string) (*domain.RecordDetail, error) {
	return query(ctx, a, func(l store.Reader) (*domain.RecordDetail, error) { return l.GetRecord(ctx, idOrKey) })
}

// ListImports returns one page of imports from new to old. An empty status does not filter.
func (a *App) ListImports(ctx context.Context, status string, page, pageSize int64) (domain.ImportPage, error) {
	return listPage(ctx, a, page, pageSize,
		func(l store.Reader) (int64, error) { return l.CountImports(ctx, status) },
		func(l store.Reader, limit, offset int64) ([]domain.ImportDetail, error) {
			return l.ListImports(ctx, status, limit, offset)
		})
}

// GetImport returns one import.
func (a *App) GetImport(ctx context.Context, id int64) (*domain.ImportDetail, error) {
	if id < 1 {
		return nil, &domain.ValidationError{Message: "Import id must be at least 1."}
	}
	return query(ctx, a, func(l store.Reader) (*domain.ImportDetail, error) { return l.GetImport(ctx, id) })
}

// ListImportErrors returns one page of the row-level errors of an import.
func (a *App) ListImportErrors(ctx context.Context, id, page, pageSize int64) (domain.ImportErrorPage, error) {
	if id < 1 {
		return domain.ImportErrorPage{}, &domain.ValidationError{Message: "Import id must be at least 1."}
	}
	return listPage(ctx, a, page, pageSize,
		func(l store.Reader) (int64, error) {
			if _, err := l.GetImport(ctx, id); err != nil {
				return 0, err
			}
			return l.CountImportErrors(ctx, id)
		},
		func(l store.Reader, limit, offset int64) ([]domain.ImportErrorSummary, error) {
			return l.ListImportErrors(ctx, id, limit, offset)
		})
}

// ListDownloads returns one page of downloads from new to old.
func (a *App) ListDownloads(ctx context.Context, filter DownloadFilter, page, pageSize int64) (domain.DownloadPage, error) {
	if filter.RecordID != nil && *filter.RecordID < 1 {
		return domain.DownloadPage{}, &domain.ValidationError{Message: "Record id must be at least 1."}
	}
	return listPage(ctx, a, page, pageSize,
		func(l store.Reader) (int64, error) { return l.CountDownloads(ctx, filter) },
		func(l store.Reader, limit, offset int64) ([]domain.DownloadDetail, error) {
			return l.ListDownloads(ctx, filter, limit, offset)
		})
}

// GetDownload returns one download.
func (a *App) GetDownload(ctx context.Context, id int64) (*domain.DownloadDetail, error) {
	if id < 1 {
		return nil, invalidDownloadID()
	}
	return query(ctx, a, func(l store.Reader) (*domain.DownloadDetail, error) { return l.GetDownload(ctx, id) })
}

// ListDownloadItems returns the links of a download with their outcome.
func (a *App) ListDownloadItems(ctx context.Context, id int64) ([]domain.DownloadItemDetail, error) {
	if id < 1 {
		return nil, invalidDownloadID()
	}
	return query(ctx, a, func(l store.Reader) ([]domain.DownloadItemDetail, error) {
		if _, err := l.GetDownload(ctx, id); err != nil {
			return nil, err
		}
		return l.ListDownloadItems(ctx, id)
	})
}

func invalidDownloadID() error {
	return &domain.ValidationError{Message: "Download id must be at least 1."}
}

// listPage returns one page of a list with the size of the whole list.
func listPage[T any](
	ctx context.Context, a *App, page, pageSize int64,
	count func(store.Reader) (int64, error), list func(library store.Reader, limit, offset int64) ([]T, error),
) (domain.Page[T], error) {
	limit, offset, err := store.NormalizePage(page, pageSize)
	if err != nil {
		return domain.Page[T]{}, err
	}
	return query(ctx, a, func(l store.Reader) (domain.Page[T], error) {
		total, err := count(l)
		if err != nil {
			return domain.Page[T]{}, err
		}
		items, err := list(l, limit, offset)
		if err != nil {
			return domain.Page[T]{}, err
		}
		return domain.NewPage(items, page, limit, total), nil
	})
}
