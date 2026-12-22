package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/yexca/recordtree/internal/app"
	"github.com/yexca/recordtree/internal/domain"
)

func (p *Program) downloadCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "download [record-id-or-key]",
		Short: "Download selected active links through MEGAcmd.",
		Args:  cobra.MaximumNArgs(1),
	}
	flags := command.Flags()
	actor := integerFlag(flags, "actor", 0, "Download the newest unfinished records of this actor id")
	count := integerFlag(flags, "count", app.DefaultActorCount, "Number of records with --actor (also --limit)")
	includePar2 := flags.Bool("include-par2", false, "Include .par2 files")
	types := flags.String("types", "", "Comma-separated file `types`, such as mp4,m4a")
	output := flags.String("output", "", "`Folder` to download into")
	yes := flags.Bool("yes", false, "Do not ask before the download")
	flags.SortFlags = false
	flags.SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		if name == "limit" {
			name = "count"
		}
		return pflag.NormalizedName(name)
	})
	command.RunE = func(command *cobra.Command, arguments []string) error {
		ofActor := flags.Changed("actor")
		if len(arguments) == 0 && !ofActor {
			return &domain.ValidationError{Message: "download requires a record id or --actor."}
		}
		if len(arguments) > 0 && ofActor {
			return &domain.ValidationError{Message: "Use either a record id or --actor, not both."}
		}
		ctx, abort := context.WithCancelCause(command.Context())
		defer abort(nil)
		hooks := app.DownloadHooks{Output: func(chunk string) { io.WriteString(p.Stdout, chunk) }}
		if !*yes {
			hooks.Confirm = func(plan *domain.DownloadPlan) bool {
				confirmed, err := p.confirm(ctx, plan)
				if err != nil {
					abort(err) // Unlike a "no", this leaves no trace in the history.
				}
				return confirmed
			}
		}
		if !flags.Changed("types") {
			types = nil
		}
		var err error
		if ofActor {
			err = p.downloadActor(ctx, app.ActorDownloadRequest{ActorID: *actor, Count: *count, IncludePar2: *includePar2, Types: types, Output: *output}, hooks)
		} else {
			err = p.downloadRecord(ctx, app.DownloadRequest{Record: arguments[0], IncludePar2: *includePar2, Types: types, Output: *output}, hooks)
		}
		if errors.Is(err, context.Canceled) && command.Context().Err() == nil {
			return context.Cause(ctx)
		}
		return err
	}
	return command
}

func (p *Program) downloadRecord(ctx context.Context, request app.DownloadRequest, hooks app.DownloadHooks) error {
	result, err := p.app.Download(ctx, request, hooks)
	if err != nil {
		return err
	}
	rows := [][]string{
		{"Download ID", fmt.Sprint(result.DownloadID)},
		{"Record group", fmt.Sprint(result.RecordGroupID)},
		{"Status", result.Status},
		{"Completed", fmt.Sprint(result.Completed)},
		{"Failed", fmt.Sprint(result.Failed)},
		{"Output", result.OutputDir},
	}
	if result.Message != nil && *result.Message != "" {
		rows = append(rows, []string{"Message", *result.Message})
	}
	if err := p.table("Download summary", []string{"Item", "Value"}, rows); err != nil {
		return err
	}
	return downloadExit(result)
}

func (p *Program) downloadActor(ctx context.Context, request app.ActorDownloadRequest, hooks app.DownloadHooks) error {
	result, err := p.app.DownloadActor(ctx, request, hooks)
	if err != nil {
		return err
	}
	if result.Message != nil && *result.Message != "" {
		_, err := fmt.Fprintln(p.Stdout, *result.Message)
		return err
	}
	var rows [][]string
	for _, download := range result.Results {
		rows = append(rows, []string{
			fmt.Sprint(download.RecordGroupID), fmt.Sprint(download.DownloadID), download.Status,
			fmt.Sprint(download.Completed), fmt.Sprint(download.Failed), download.OutputDir,
		})
	}
	header := []string{"Record group", "Download ID", "Status", "Completed", "Failed", "Output"}
	if err := p.table("Actor download summary", header, rows); err != nil {
		return err
	}
	return downloadExit(result.Results...)
}

// downloadExit returns the exit code for downloads, or nil when all of them are fine.
func downloadExit(downloads ...domain.DownloadExecutionResult) error {
	for _, exit := range []struct {
		status string
		code   exitCode
	}{{"interrupted", exitInterrupted}, {"blocked", exitBlocked}, {"failed", exitFailed}} {
		if slices.ContainsFunc(downloads, func(download domain.DownloadExecutionResult) bool { return download.Status == exit.status }) {
			return exit.code
		}
	}
	return nil
}

// confirm shows a plan and asks whether to carry it out.
func (p *Program) confirm(ctx context.Context, plan *domain.DownloadPlan) (bool, error) {
	var types []string
	for _, link := range plan.SelectedLinks {
		types = append(types, dash(link.FileType))
	}
	slices.Sort(types)
	excluded := "yes"
	if plan.IncludePar2 {
		excluded = "no"
	}
	if err := p.table("Download plan", []string{"Item", "Value"}, [][]string{
		{"Record", fmt.Sprintf("%d %s %s", plan.RecordGroupID, plan.Actor, plan.Title)},
		{"Output", plan.OutputDir},
		{"Files", fmt.Sprint(len(plan.SelectedLinks))},
		{"Types", strings.Join(slices.Compact(types), ", ")},
		{"Selected size", domain.FormatBytes(&plan.SelectedBytes)},
		{"Safety margin", domain.FormatBytes(&plan.MarginBytes)},
		{"Required", domain.FormatBytes(&plan.RequiredBytes)},
		{"Free", domain.FormatBytes(plan.FreeBytesBefore)},
		{"Exclude .par2", excluded},
	}); err != nil {
		return false, err
	}
	return p.askYesNo(ctx, "Continue with download?")
}

// askYesNo asks until the user answers. An empty answer is a no.
func (p *Program) askYesNo(ctx context.Context, question string) (bool, error) {
	for {
		answer, err := p.ask(ctx, question+" [y/N]: ")
		if err != nil {
			return false, err
		}
		switch strings.ToLower(domain.Strip(answer)) {
		case "y", "yes":
			return true, nil
		case "", "n", "no":
			return false, nil
		}
		fmt.Fprintln(p.Stdout, "Please answer y or n.")
	}
}
