package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/yexca/recordtree/internal/domain"
)

func (p *Program) initCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Create local config, database, download, and log paths.",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			result, err := p.app.Init(command.Context())
			if err != nil {
				return err
			}
			return p.table("RecordTree initialized", []string{"Item", "Path"}, [][]string{
				{"Config", result.ConfigPath},
				{"Database", result.DatabasePath},
				{"Downloads", result.DownloadsDir},
				{"Logs", result.LogsDir},
				{"Cache", result.CacheDir},
				{"Schema", result.SchemaVersion},
			})
		},
	}
}

func (p *Program) doctorCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check local configuration and external dependencies.",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			result, err := p.app.Doctor(command.Context())
			if err != nil {
				return err
			}
			var rows [][]string
			for _, check := range result.Checks {
				rows = append(rows, []string{check.Name, check.Status, check.Message})
			}
			if err := p.table("Doctor", []string{"Check", "Status", "Message"}, rows); err != nil {
				return err
			}
			if !result.OK() {
				return exitCode(exitUnhealthy)
			}
			return nil
		},
	}
}

func (p *Program) statsCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "stats",
		Short: "Show database statistics.",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			stats, err := p.app.Stats(command.Context())
			if err != nil {
				return err
			}
			if err := p.table("RecordTree stats", []string{"Item", "Value"}, [][]string{
				{"Record groups", fmt.Sprint(stats.TotalRecordGroups)},
				{"Active links", fmt.Sprint(stats.ActiveLinkCount)},
				{"Inactive historical links", fmt.Sprint(stats.InactiveLinkCount)},
				{"Actors", fmt.Sprint(stats.ActorCount)},
				{"Sources", fmt.Sprint(stats.SourceCount)},
				{"Downloaded all", fmt.Sprint(stats.DownloadedAll)},
				{"Downloaded partial", fmt.Sprint(stats.DownloadedPartial)},
				{"Downloaded none", fmt.Sprint(stats.DownloadedNone)},
				{"Downloaded unknown", fmt.Sprint(stats.DownloadedUnknown)},
			}); err != nil {
				return err
			}
			var imports, downloads [][]string
			for _, item := range stats.RecentImports {
				imports = append(imports, []string{
					fmt.Sprint(item.ID), item.SourceFileName, item.StartedAt, item.Status, fmt.Sprint(item.TotalRows), fmt.Sprint(item.ErrorCount),
				})
			}
			for _, item := range stats.RecentDownloads {
				downloads = append(downloads, []string{
					fmt.Sprint(item.ID), fmt.Sprint(item.RecordGroupID), item.RequestedAt, item.Status,
					domain.FormatBytes(&item.SelectedBytes), dash(item.Message),
				})
			}
			if err := p.table("\nRecent imports", []string{"id", "file", "started_at", "status", "rows", "errors"}, imports); err != nil {
				return err
			}
			return p.table("\nRecent downloads", []string{"id", "record", "requested_at", "status", "selected", "message"}, downloads)
		},
	}
}

func (p *Program) searchActorCommand() *cobra.Command {
	command := &cobra.Command{Use: "search-actor <name>", Short: "Search actors by name and show their ids.", Args: cobra.ExactArgs(1)}
	limit := limitFlag(command)
	command.RunE = func(command *cobra.Command, arguments []string) error {
		actors, err := p.app.SearchActors(command.Context(), arguments[0], *limit)
		if err != nil {
			return err
		}
		var rows [][]string
		for _, actor := range actors {
			rows = append(rows, []string{fmt.Sprint(actor.ID), actor.Name, fmt.Sprint(actor.RecordCount), fmt.Sprint(actor.UndownloadedCount)})
		}
		return p.table("Actor search", []string{"id", "actor", "records", "undownloaded"}, rows)
	}
	return command
}

func (p *Program) actorRecordsCommand() *cobra.Command {
	command := &cobra.Command{Use: "actor-records <actor-id>", Short: "List records for an actor id.", Args: oneID}
	limit := limitFlag(command)
	command.RunE = func(command *cobra.Command, arguments []string) error {
		id, _ := domain.ParseInteger(arguments[0]) // Checked by oneID.
		records, err := p.app.ListActorRecords(command.Context(), id, *limit)
		return p.records("Actor records", records, err)
	}
	return command
}

func (p *Program) searchTitleCommand() *cobra.Command {
	return p.searchCommand("search-title <keyword>", "Search records by title or upload title.", "Title search", p.app.SearchTitle)
}

func (p *Program) searchSourceCommand() *cobra.Command {
	return p.searchCommand("search-source <source>", "Search records by source name.", "Source search", p.app.SearchSource)
}

func (p *Program) searchCommand(
	use, short, title string, search func(ctx context.Context, text string, limit int64) ([]domain.RecordSummary, error),
) *cobra.Command {
	command := &cobra.Command{Use: use, Short: short, Args: cobra.ExactArgs(1)}
	limit := limitFlag(command)
	command.RunE = func(command *cobra.Command, arguments []string) error {
		records, err := search(command.Context(), arguments[0], *limit)
		return p.records(title, records, err)
	}
	return command
}

func (p *Program) searchDateCommand() *cobra.Command {
	command := &cobra.Command{Use: "search-date", Short: "Search records by delivery date range.", Args: cobra.NoArgs}
	from := command.Flags().String("from", "", "First delivery `date`, such as 2026-01-31")
	to := command.Flags().String("to", "", "Last delivery `date`")
	limit := limitFlag(command)
	command.RunE = func(command *cobra.Command, _ []string) error {
		records, err := p.app.SearchDate(command.Context(), *from, *to, *limit)
		return p.records("Date search", records, err)
	}
	return command
}

func (p *Program) listUndownloadedCommand() *cobra.Command {
	command := &cobra.Command{
		Use: "list-undownloaded", Aliases: []string{"list-undownload"}, Short: "List records with active links not marked completed.", Args: cobra.NoArgs,
	}
	actor := command.Flags().String("actor", "", "Part of the actor's `name`")
	actorID := integerFlag(command.Flags(), "actor-id", 0, "Id of the actor")
	source := command.Flags().String("source", "", "Part of the source `name`")
	limit := limitFlag(command)
	command.RunE = func(command *cobra.Command, _ []string) error {
		if !command.Flags().Changed("actor-id") {
			actorID = nil
		}
		records, err := p.app.ListUndownloaded(command.Context(), *actor, *source, actorID, *limit)
		return p.records("Undownloaded records", records, err)
	}
	return command
}

// records shows the records of a search that ended with err.
func (p *Program) records(title string, records []domain.RecordSummary, err error) error {
	if err != nil {
		return err
	}
	var rows [][]string
	for _, record := range records {
		rows = append(rows, []string{
			fmt.Sprint(record.ID), dash(record.DeliveryDate), dash(&record.Actor), record.Title, dash(&record.Source),
			domain.FormatBytes(record.SizeBytes), fmt.Sprint(record.ActiveLinks), record.Downloaded,
		})
	}
	return p.table(title, []string{"id", "delivery_date", "actor", "title", "source", "size", "active_links", "downloaded"}, rows)
}

func (p *Program) infoCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "info <record-id-or-key>",
		Short: "Show record details and active links.",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			record, err := p.app.GetRecord(command.Context(), arguments[0])
			if err != nil {
				return err
			}
			if err := p.table("Record group", []string{"Item", "Value"}, [][]string{
				{"id", fmt.Sprint(record.ID)},
				{"source_key", record.SourceKey},
				{"actor", record.Actor},
				{"delivery_date", dash(record.DeliveryDate)},
				{"entry_date", dash(record.EntryDate)},
				{"title", record.Title},
				{"source", dash(&record.Source)},
				{"upload_title", record.UploadTitle},
				{"note", dash(record.Note)},
				{"size", domain.FormatBytes(record.SizeBytes)},
				{"active_links", fmt.Sprint(record.ActiveLinks)},
				{"downloaded", record.Downloaded},
			}); err != nil {
				return err
			}
			var links [][]string
			for _, link := range record.Links {
				links = append(links, []string{
					fmt.Sprint(link.LinkOrder), dash(link.FileType), dash(link.FileName), domain.FormatBytes(&link.SizeBytes), link.Status,
					domain.PreviewURL(link.MegaURL),
				})
			}
			if err := p.table("\nActive links", []string{"order", "type", "file", "size", "status", "url"}, links); err != nil {
				return err
			}
			if record.InactiveLinkCount > 0 {
				_, err = fmt.Fprintf(p.Stdout, "Historical inactive links: %d\n", record.InactiveLinkCount)
			}
			return err
		},
	}
}

// dash replaces a missing or empty text.
func dash(text *string) string {
	if text == nil || *text == "" {
		return "-"
	}
	return *text
}
