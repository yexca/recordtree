package main

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"log"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/yexca/recordtree/internal/app"
	"github.com/yexca/recordtree/internal/config"
	"github.com/yexca/recordtree/internal/store"
	"github.com/yexca/recordtree/internal/workbook/workbooktest"
)

var (
	actors = []string{
		"Aoi Hoshino", "Mika Tanaka", "Rin Kisaragi", "Yui Sakuragi", "Hana Mizuki", "Sora Amane",
		"Nana Kurosawa", "Kaede Shiraishi", "Mio Asakura", "Ren Takamiya", "Akari Fujisaki",
		"Saki Morimoto", "Haruka Ichinose", "Emi Kanzaki", "星野あおい", "桜木ゆい", "水城はな",
		"天音そら", "Luna Whitfield", "Chloe Marchetti", "Ivy Laurent", "Mona Reyes",
		"Kiri & Momo", "Studio Hinata", "Tsubaki", "Yuzu", "Hikari Natsume", "Reina Kujo",
	}
	platforms = []string{"Fantia", "Patreon", "Fanbox", "Gumroad", "OnlyFans", "SubscribeStar", "niconico", "Ci-en"}
	words     = []string{
		"Summer", "Night", "Live", "Stream", "Archive", "Special", "Behind the scenes", "Collection",
		"Session", "Birthday", "Studio", "Morning", "Rehearsal", "Q&A", "Anniversary", "Unreleased",
		"Director's cut", "Vlog", "ASMR", "Talk", "Cover", "Acoustic", "Remaster", "Bonus",
	}
	japaneseTitles = []string{
		"夏の配信アーカイブ", "誕生日記念ライブ", "朝の雑談", "スタジオ収録", "未公開映像まとめ", "年末スペシャル", "ASMR 耳かき", "歌枠リクエスト",
	}
	notes     = []string{"", "", "", "", "", "", "re-upload", "part 3 missing", "higher bitrate version available", "duplicate of an older post?"}
	fileTypes = []string{".mp4", ".mp4", ".mp4", ".mp4", ".mp4", ".m4a", ".m4a", ".zip", ".jpg", ".par2", ".mkv"}
	fileCount = []int{1, 1, 2, 3, 3, 4, 5, 6, 8, 12}
	years     = []int{2022, 2023, 2024, 2024, 2025, 2025, 2026}
)

const gigabyte = 1 << 30

// link is one item of the column for MEGA links.
type link struct {
	URL      string `json:"MEGALinks"`
	Size     int64  `json:"Size"`
	FileName string `json:"FileNames"`
}

// record is one row of the workbook.
type record struct {
	actor, date, title, note, platform string
	links                              []link
}

func pick[T any](random *rand.Rand, values []T) T { return values[random.IntN(len(values))] }

// sample returns different values in random order.
func sample(random *rand.Rand, values []string, count int) []string {
	values = slices.Clone(values)
	random.Shuffle(len(values), func(i, j int) { values[i], values[j] = values[j], values[i] })
	return values[:count]
}

func newTitle(random *rand.Rand, index int) string {
	switch roll := random.Float64(); {
	case roll < 0.15:
		return fmt.Sprintf("%s #%d", pick(random, japaneseTitles), 1+random.IntN(60))
	case roll < 0.22: // Long titles show how tables and the drawer shorten them.
		return fmt.Sprintf("%s — Extended Edition Part %d", strings.Join(sample(random, words, 9), " "), 1+random.IntN(9))
	default:
		return fmt.Sprintf("%s #%d", strings.Join(sample(random, words, 2+random.IntN(4)), " "), index%97+1)
	}
}

func newRecord(random *rand.Rand, index int) record {
	r := record{actor: pick(random, actors), title: newTitle(random, index), note: pick(random, notes)}
	if random.Float64() < 0.08 {
		r.actor += ", " + pick(random, actors)
	}
	if random.Float64() >= 0.05 {
		r.date = fmt.Sprintf("%d-%02d-%02d", pick(random, years), 1+random.IntN(12), 1+random.IntN(28))
	}
	if random.Float64() >= 0.2 { // The export leaves the platform of some rows empty.
		r.platform = pick(random, platforms)
	}
	for range pick(random, fileCount) {
		fileType := pick(random, fileTypes)
		size := int64((0.02 + 4.18*random.Float64()) * gigabyte)
		if fileType == ".jpg" {
			size = 200_000 + random.Int64N(8_800_000)
		}
		r.links = append(r.links, link{
			URL:  fmt.Sprintf("https://mega.example.invalid/file/%010x#%016x", random.Uint64()>>24, random.Uint64()),
			Size: size, FileName: fmt.Sprintf("[%s][%s][%s]%s", r.actor, r.date, r.title, fileType),
		})
	}
	return r
}

// withoutLostLinks returns the record as a later export lists it: some records lose one link and a
// few lose all.
func (r record) withoutLostLinks(random *rand.Rand) record {
	switch roll := random.Float64(); {
	case roll < 0.04:
		r.links = nil
	case roll < 0.14 && len(r.links) > 2:
		r.links = r.links[:len(r.links)-1]
	}
	return r
}

// row returns the cells of a record.
func (r record) row() ([]any, error) {
	links, err := json.Marshal(map[string][]link{"MEGALinks": r.links})
	if err != nil {
		return nil, err
	}
	var video, audio int64
	for _, link := range r.links {
		if strings.HasSuffix(link.FileName, ".m4a") {
			audio += link.Size
		} else {
			video += link.Size
		}
	}
	size := func(bytes int64) string { return fmt.Sprintf("%.2f GB", float64(bytes)/gigabyte) }
	return []any{
		r.actor, r.date, r.title, r.date, r.note, "[" + r.actor + "] " + r.title, nil, r.platform, string(links), size(video), size(audio),
	}, nil
}

// fatal ends the program where a test helper would end its test.
type fatal struct{ testing.TB }

func (fatal) Helper()                           {}
func (fatal) Fatal(arguments ...any)            { log.Fatal(arguments...) }
func (fatal) Fatalf(format string, args ...any) { log.Fatalf(format, args...) }

// fill creates the library in the working directory: it imports two versions of one export and adds
// a history of downloads.
func fill(ctx context.Context, seed uint64, count int) error {
	random := rand.New(rand.NewPCG(seed, 0))
	records := make([]record, count)
	for i := range records {
		records[i] = newRecord(random, i)
	}
	service := app.New()
	defer service.Close()
	for _, later := range []bool{false, true} {
		rows := [][]any{{
			"Stream_Cv", "Stream_Date", "Stream_title", "Stream_EnterDate", "Stream_Remark", "Stream_Alltitle", "Stream_CVSign",
			"Stream_Planform", "Stream_MEGALinks", "Stream_MovieSize", "Stream_m4aSize",
		}}
		for _, record := range records {
			if later {
				record = record.withoutLostLinks(random)
			}
			row, err := record.row()
			if err != nil {
				return err
			}
			rows = append(rows, row)
		}
		workbooktest.WriteRows(fatal{}, workbookName, rows...)
		if _, err := service.Import(ctx, workbookName, app.ImportOptions{}); err != nil {
			return err
		}
	}
	if err := addDownloads(ctx, random); err != nil {
		return err
	}
	stats, err := service.Stats(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("Created a demo with %d records, %d actors, and %d links.\n", stats.TotalRecordGroups, stats.ActorCount, stats.ActiveLinkCount)
	return nil
}

// addDownloads records downloads of the last four months: about a third of the records are complete,
// and others are partly downloaded or failed.
func addDownloads(ctx context.Context, random *rand.Rand) error {
	path := config.Default().DatabasePath
	db, err := store.Open(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	links, err := db.ListLinks(ctx)
	if err != nil {
		return err
	}
	groups := map[int64][]store.StoredLink{}
	var order []int64
	for _, link := range links {
		if link.IsDeleted {
			continue
		}
		if groups[link.RecordGroupID] == nil {
			order = append(order, link.RecordGroupID)
		}
		groups[link.RecordGroupID] = append(groups[link.RecordGroupID], link)
	}

	ages := map[int64]int{} // Hours by the id of a download.
	err = db.Write(ctx, func(tx *store.Tx) error {
		for _, group := range order {
			completed, failed := groups[group], []store.StoredLink(nil)
			switch roll := random.Float64(); {
			case roll < 0.38:
			case roll < 0.56:
				cut := 1 + random.IntN(max(1, len(completed)-1))
				if random.Float64() < 0.5 {
					failed = completed[cut:]
				}
				completed = completed[:cut]
			default:
				continue
			}
			download := store.NewDownload{
				RecordGroupID: group, OutputDir: fmt.Sprintf("downloads/demo/%d", group), FreeBytesBefore: new(int64(500 * gigabyte)), Status: "completed",
			}
			for _, link := range slices.Concat(completed, failed) {
				download.SelectedBytes += link.SizeBytes
			}
			if len(failed) > 0 {
				download.Status, download.Message = "failed", new("mega-get exited with code 1")
			}
			id, err := tx.CreateDownload(ctx, download)
			if err != nil {
				return err
			}
			ages[id] = 1 + random.IntN(24*120)
			for i, link := range slices.Concat(completed, failed) {
				item, err := tx.CreateDownloadItem(ctx, id, link.ID)
				if err != nil {
					return err
				}
				status, exitCode, message := "completed", int64(0), (*string)(nil)
				if i >= len(completed) {
					status, exitCode, message = "failed", 1, new("Transfer failed")
				}
				if err := tx.FinishDownloadItem(ctx, item, status, &exitCode, message); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	// The program records downloads only at the present time.
	plain, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer plain.Close()
	tx, err := plain.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, hours := range ages {
		if _, err := tx.ExecContext(ctx, `UPDATE downloads SET requested_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', ?) WHERE id = ?`, fmt.Sprintf("-%d hours", hours), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
