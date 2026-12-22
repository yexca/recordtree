// Package transfer plans downloads, runs them through MEGAcmd, and records every attempt. It also
// manages the login that downloads need.
package transfer

import (
	"path/filepath"
	"sync"

	"github.com/yexca/recordtree/internal/store"
)

// Service downloads records. It is safe for concurrent use.
type Service struct {
	db         *store.DB
	configPath string
	disk       Disk
	timing     timing
	folders    sync.Map // Locks of the folders of links in use, by path.
}

// New returns a service for a library. It reads the configuration file again for every operation,
// so changed settings apply to the next one.
func New(db *store.DB, configPath string, disk Disk) *Service {
	return &Service{db: db, configPath: configPath, disk: disk, timing: newTiming()}
}

// Request asks to download links of one record.
type Request struct {
	Record           string  // Record id or source key.
	IncludePar2      bool    // Adds .par2 files, which the settings may include anyway.
	Types            *string // Comma-separated file types; nil or blank allows all.
	Output           string  // Folder to download into; empty applies the folder template.
	OnlyUndownloaded bool    // Leaves out completed links.
	// LinkIDs selects exactly these links, so IncludePar2 and Types do not apply. Nil selects by
	// the filters, and an empty list selects nothing.
	LinkIDs []int64
}

// Target returns the "target" of a job that runs the request, as the API shows it.
func (r Request) Target() any {
	return struct {
		Record string `json:"record_id_or_key"`
	}{r.Record}
}

// Options returns the "options" of a job that runs the request, as the API shows them.
func (r Request) Options() any {
	return struct {
		IncludePar2      bool     `json:"include_par2"`
		Types            *string  `json:"types"`
		Output           *string  `json:"output"`
		OnlyUndownloaded bool     `json:"only_undownloaded"`
		LinkIDs          *[]int64 `json:"link_ids"`
	}{r.IncludePar2, r.Types, optionalPath(r.Output), r.OnlyUndownloaded, optionalList(r.LinkIDs)}
}

// DefaultActorCount is the number of records of an actor batch when the user names none.
const DefaultActorCount = 3

// ActorRequest asks to download the undownloaded links of an actor's newest unfinished records.
type ActorRequest struct {
	ActorID     int64
	Count       int64 // Number of records.
	IncludePar2 bool
	Types       *string
	Output      string // Folder that gets a folder per record; empty applies the folder template.
}

// Target returns the "target" of a job that runs the request, as the API shows it.
func (r ActorRequest) Target() any {
	return struct {
		ActorID int64 `json:"actor_id"`
	}{r.ActorID}
}

// Options returns the "options" of a job that runs the request, as the API shows them.
func (r ActorRequest) Options() any {
	return struct {
		Count       int64   `json:"count"`
		IncludePar2 bool    `json:"include_par2"`
		Types       *string `json:"types"`
		Output      *string `json:"output"`
	}{r.Count, r.IncludePar2, r.Types, optionalPath(r.Output)}
}

func optionalPath(path string) *string {
	if path == "" {
		return nil
	}
	return new(filepath.Clean(path))
}

// optionalList keeps the difference between no list and an empty one, which JSON would drop.
func optionalList(ids []int64) *[]int64 {
	if ids == nil {
		return nil
	}
	return &ids
}
