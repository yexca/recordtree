package importer

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/store"
)

// library is the content of a workbook as the database will hold it: one entry per source key and
// each MEGA URL once.
type library struct {
	entries    []entry
	repeats    []*domain.ImportRowError // One for each repeated URL.
	mergedKeys int                      // Source keys of more than one row.
	mergedRows int                      // Rows that joined an earlier one.
}

type entry struct {
	record    *domain.ImportRecord
	sourceKey string
}

// newLibrary merges rows with the same source key into the first of them and then keeps each URL
// on the first row that lists it. A row that loses all of its links that way is left out. It
// changes the links of the records.
func newLibrary(records []*domain.ImportRecord) *library {
	l := &library{}
	l.mergeRows(records)
	l.dropRepeatedURLs()
	return l
}

func (l *library) mergeRows(records []*domain.ImportRecord) {
	indexes := map[string]int{}
	merged := map[string]bool{}
	for _, record := range records {
		key := domain.BuildSourceKey(record)
		index, exists := indexes[key]
		if !exists {
			indexes[key] = len(l.entries)
			l.entries = append(l.entries, entry{record, key})
			continue
		}
		merged[key] = true
		l.mergedRows++
		first := l.entries[index].record
		listed := map[string]bool{}
		for _, link := range first.Links {
			listed[link.MegaURL] = true
		}
		for _, link := range record.Links {
			if !listed[link.MegaURL] {
				first.Links = append(first.Links, link)
			}
		}
		renumber(first.Links)
	}
	l.mergedKeys = len(merged)
}

func (l *library) dropRepeatedURLs() {
	firstRows := map[string]int64{}
	kept := l.entries[:0]
	for _, e := range l.entries {
		links := make([]domain.LinkItem, 0, len(e.record.Links))
		for _, link := range e.record.Links {
			if row, repeated := firstRows[link.MegaURL]; repeated {
				l.repeats = append(l.repeats, &domain.ImportRowError{
					ErrorType: "duplicate_url",
					Message:   fmt.Sprintf("MEGA URL is already listed in row %d.", row),
					RowNumber: e.record.SourceRowNumber,
					SourceKey: &e.sourceKey,
					RawValue:  new(link.MegaURL),
				})
				continue
			}
			firstRows[link.MegaURL] = *e.record.SourceRowNumber
			links = append(links, link)
		}
		if len(links) < len(e.record.Links) {
			if len(links) == 0 {
				continue
			}
			renumber(links)
			e.record.Links = links
		}
		kept = append(kept, e)
	}
	l.entries = kept
}

func renumber(links []domain.LinkItem) {
	for i := range links {
		links[i].LinkOrder = int64(i) + 1
	}
}

// syncer makes the database hold a library, inside one write transaction.
type syncer struct {
	tx    *store.Tx
	now   string
	stats *domain.ImportStats

	groups      map[int64]*store.StoredGroup // As they were before the import.
	links       map[string]*store.StoredLink // As they were before the import, by URL.
	activeLinks map[int64]int                // Number of links of each group before the import.
	groupsByKey map[string][]*store.StoredGroup

	listedGroups   map[int64]bool
	listedLinks    map[int64]bool
	unchangedLinks []int64
}

// syncLibrary writes the entries of a library and then retires the groups and links that it does not
// list. progress gets the number of entries written so far.
//
// An entry keeps the group that already owns most of its URLs, so an edit of its metadata, such as
// a new source name, keeps the group id. A link is identified by its URL, so its download history
// follows it through changes of the link set and between groups. Retired groups and links are only
// marked as deleted, and come back when a later workbook lists them again. Unless allowLargeRemoval
// is set, retiring too many groups at once is an error, before anything is written.
func syncLibrary(
	ctx context.Context, tx *store.Tx, l *library, allowLargeRemoval bool, stats *domain.ImportStats, progress func(written int64),
) error {
	s := &syncer{
		tx: tx, now: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), stats: stats,
		listedGroups: map[int64]bool{}, listedLinks: map[int64]bool{},
	}
	if err := s.load(ctx); err != nil {
		return err
	}
	assigned := s.assignGroups(l.entries)
	if !allowLargeRemoval {
		if err := s.checkRemoval(assigned); err != nil {
			return err
		}
	}
	for i, group := range assigned {
		var err error
		if group == nil {
			err = s.insert(ctx, l.entries[i])
		} else {
			err = s.update(ctx, group, l.entries[i])
		}
		if err != nil {
			return err
		}
		progress(int64(i) + 1)
	}
	return s.retire(ctx)
}

func (s *syncer) load(ctx context.Context) error {
	groups, err := s.tx.ListGroups(ctx)
	if err != nil {
		return err
	}
	links, err := s.tx.ListLinks(ctx)
	if err != nil {
		return err
	}
	s.groups = make(map[int64]*store.StoredGroup, len(groups))
	s.groupsByKey = make(map[string][]*store.StoredGroup, len(groups))
	for i := range groups {
		group := &groups[i]
		s.groups[group.ID] = group
		s.groupsByKey[group.SourceKey] = append(s.groupsByKey[group.SourceKey], group)
	}
	s.links = make(map[string]*store.StoredLink, len(links))
	s.activeLinks = map[int64]int{}
	for i := range links {
		link := &links[i]
		s.links[link.MegaURL] = link
		if !link.IsDeleted {
			s.activeLinks[link.RecordGroupID]++
		}
	}
	return nil
}

// assignGroups returns the group that each entry updates, or nil for a new one.
//
// An entry first claims the group that owns the most of its URLs. An entry without a claim then
// takes an unclaimed group with the same source key. Each group is claimed at most once.
func (s *syncer) assignGroups(entries []entry) []*store.StoredGroup {
	type claim struct {
		shared, index int
		groupID       int64
	}
	var claims []claim
	for index, e := range entries {
		shared := map[int64]int{}
		for _, item := range e.record.Links {
			if link := s.links[item.MegaURL]; link != nil {
				shared[link.RecordGroupID]++
			}
		}
		for groupID, count := range shared {
			claims = append(claims, claim{count, index, groupID})
		}
	}
	slices.SortFunc(claims, func(a, b claim) int {
		return cmp.Or(cmp.Compare(b.shared, a.shared), cmp.Compare(a.index, b.index), cmp.Compare(a.groupID, b.groupID))
	})
	assigned := make([]*store.StoredGroup, len(entries))
	claimed := map[int64]bool{}
	for _, c := range claims {
		if assigned[c.index] == nil && !claimed[c.groupID] {
			assigned[c.index] = s.groups[c.groupID]
			claimed[c.groupID] = true
		}
	}

	for index, e := range entries {
		if assigned[index] != nil {
			continue
		}
		// Prefer a live group, then the newest one.
		var best *store.StoredGroup
		for _, group := range s.groupsByKey[e.sourceKey] {
			if !claimed[group.ID] && (best == nil || !group.IsDeleted || best.IsDeleted) {
				best = group // Groups are in the order of their ids.
			}
		}
		if best != nil {
			assigned[index] = best
			claimed[best.ID] = true
		}
	}
	return assigned
}

// checkRemoval returns an error when too many live groups are not assigned to an entry.
func (s *syncer) checkRemoval(assigned []*store.StoredGroup) error {
	var active, kept int64
	for _, group := range s.groups {
		if !group.IsDeleted {
			active++
		}
	}
	for _, group := range assigned { // Each group is assigned at most once.
		if group != nil && !group.IsDeleted {
			kept++
		}
	}
	if removed := active - kept; removed*100 > active*largeRemovalPercent {
		return &domain.LargeRemovalError{Removed: removed, Active: active}
	}
	return nil
}

func (s *syncer) insert(ctx context.Context, e entry) error {
	groupID, err := s.tx.InsertGroup(ctx, e.record, e.sourceKey, s.now)
	if err != nil {
		return err
	}
	if err := s.tx.ReplaceActorMapping(ctx, groupID, e.record.ActorRaw); err != nil {
		return err
	}
	if err := s.tx.ReplaceSourceMapping(ctx, groupID, e.record.SourceName); err != nil {
		return err
	}
	if _, err := s.writeLinks(ctx, groupID, e.record.Links); err != nil {
		return err
	}
	s.listedGroups[groupID] = true
	s.stats.InsertedGroups++
	return nil
}

func (s *syncer) update(ctx context.Context, group *store.StoredGroup, e entry) error {
	record := e.record
	revived := group.IsDeleted
	changed := revived || group.GroupMetadata != store.NewGroupMetadata(record, e.sourceKey)
	var err error
	if changed {
		err = s.tx.UpdateGroup(ctx, group.ID, record, e.sourceKey, s.now)
	} else {
		err = s.tx.TouchGroup(ctx, group.ID, record.SourceRowNumber, s.now)
	}
	if err != nil {
		return err
	}
	if revived || group.ActorRaw != record.ActorRaw {
		if err := s.tx.ReplaceActorMapping(ctx, group.ID, record.ActorRaw); err != nil {
			return err
		}
	}
	if revived || group.SourceName != record.SourceName {
		if err := s.tx.ReplaceSourceMapping(ctx, group.ID, record.SourceName); err != nil {
			return err
		}
	}
	linksChanged, err := s.writeLinks(ctx, group.ID, record.Links)
	if err != nil {
		return err
	}
	s.listedGroups[group.ID] = true
	if linksChanged {
		s.stats.LinkSetsChanged++
	}
	if changed || linksChanged {
		s.stats.UpdatedGroups++
	} else {
		s.stats.UnchangedGroups++
	}
	return nil
}

// writeLinks writes the links of a group and reports whether its link set changed, also by a link
// that the group no longer lists.
func (s *syncer) writeLinks(ctx context.Context, groupID int64, items []domain.LinkItem) (changed bool, err error) {
	kept := 0
	for i := range items {
		item := &items[i]
		link := s.links[item.MegaURL]
		if link == nil {
			linkID, err := s.tx.InsertLink(ctx, groupID, item, s.now)
			if err != nil {
				return false, err
			}
			s.stats.InsertedLinks++
			s.listedLinks[linkID] = true
			changed = true
			continue
		}
		s.listedLinks[link.ID] = true
		stays := !link.IsDeleted && link.RecordGroupID == groupID
		if stays {
			kept++
		}
		if stays && link.LinkMetadata == store.NewLinkMetadata(item) {
			s.unchangedLinks = append(s.unchangedLinks, link.ID)
			continue
		}
		if err := s.tx.UpdateLink(ctx, link.ID, groupID, item, s.now); err != nil {
			return false, err
		}
		changed = true
	}
	return changed || kept < s.activeLinks[groupID], nil
}

// retire marks what the entries did not list as deleted and removes names without records.
func (s *syncer) retire(ctx context.Context) error {
	if err := s.tx.TouchLinks(ctx, s.unchangedLinks, s.now); err != nil {
		return err
	}
	var links, groups []int64
	for _, link := range s.links {
		if !link.IsDeleted && !s.listedLinks[link.ID] {
			links = append(links, link.ID)
		}
	}
	for _, group := range s.groups {
		if !group.IsDeleted && !s.listedGroups[group.ID] {
			groups = append(groups, group.ID)
		}
	}
	s.stats.RemovedLinks += int64(len(links))
	s.stats.RemovedGroups += int64(len(groups))
	for _, step := range []func() error{
		func() error { return s.tx.MarkLinksDeleted(ctx, links, s.now) },
		func() error { return s.tx.MarkGroupsDeleted(ctx, groups, s.now) },
		func() error { return s.tx.RemoveActorMappings(ctx, groups) },
		func() error { return s.tx.RemoveSourceMappings(ctx, groups) },
		func() error { return s.tx.PruneUnusedActors(ctx) },
		func() error { return s.tx.PruneUnusedSources(ctx) },
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}
