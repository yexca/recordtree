package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/ncruces/zenity"
	"github.com/spf13/cobra"

	"github.com/yexca/recordtree/internal/app"
	"github.com/yexca/recordtree/internal/domain"
	"github.com/yexca/recordtree/internal/importer"
)

func (p *Program) importCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "import [path]",
		Short: "Import a Record Tree workbook as the complete current library.",
		Long: "Import a Record Tree workbook as the complete current library.\n\n" +
			"Without a path, a file picker opens, or you are asked for the full path.",
		Args: cobra.MaximumNArgs(1),
	}
	allowRemoval := command.Flags().Bool("allow-removal", false, "Do not ask when the workbook leaves out many records of the library")
	command.RunE = func(command *cobra.Command, arguments []string) error {
		path := slices.Concat(arguments, []string{""})[0]
		if len(arguments) == 0 {
			var err error
			if path, err = p.chooseFile(command.Context()); err != nil {
				return err
			}
		}
		result, err := p.importFile(command.Context(), path, *allowRemoval)
		if err != nil {
			return err
		}
		return p.importSummary(result)
	}
	return command
}

// importFile imports a workbook. When it leaves out many records, the user decides.
func (p *Program) importFile(ctx context.Context, path string, allowRemoval bool) (domain.ImportResult, error) {
	progress := &progressLine{out: p.Stderr, width: terminalWidth(p.Stderr)}
	result, err := p.app.Import(ctx, path, app.ImportOptions{AllowLargeRemoval: allowRemoval, Progress: progress.show})
	progress.clear()
	if _, refused := errors.AsType[*domain.LargeRemovalError](err); !refused {
		return result, err
	}
	code := exitCode(p.report(ctx, err))
	allowed, err := p.askYesNo(ctx, "Import it again and allow the removal?")
	switch {
	case errors.Is(err, errAborted): // Nobody is there to answer.
		fmt.Fprintln(p.Stderr, "Use --allow-removal to import it without this question.")
		return result, code
	case err != nil:
		return result, err
	case !allowed:
		return result, code
	}
	return p.importFile(ctx, path, true)
}

func (p *Program) importSummary(result domain.ImportResult) error {
	rows := [][]string{
		{"Import ID", fmt.Sprint(result.ImportID)},
		{"Source", result.SourcePath},
		{"Status", result.Status},
		{"Total rows", fmt.Sprint(result.Stats.TotalRows)},
		{"Inserted groups", fmt.Sprint(result.Stats.InsertedGroups)},
		{"Updated groups", fmt.Sprint(result.Stats.UpdatedGroups)},
		{"Unchanged groups", fmt.Sprint(result.Stats.UnchangedGroups)},
		{"Removed groups", fmt.Sprint(result.Stats.RemovedGroups)},
		{"Link sets changed", fmt.Sprint(result.Stats.LinkSetsChanged)},
		{"Inserted links", fmt.Sprint(result.Stats.InsertedLinks)},
		{"Removed links", fmt.Sprint(result.Stats.RemovedLinks)},
		{"Errors", fmt.Sprint(result.Stats.ErrorCount)},
	}
	if result.ErrorCSVPath != nil {
		rows = append(rows, []string{"Error CSV", *result.ErrorCSVPath})
	}
	if len(result.ExtraColumns) > 0 {
		rows = append(rows, []string{"Extra columns", strings.Join(result.ExtraColumns, ", ")})
	}
	if result.Notes != nil && *result.Notes != "" {
		rows = append(rows, []string{"Notes", *result.Notes})
	}
	return p.table("Import summary", []string{"Item", "Value"}, rows)
}

// chooseFile lets the user pick the workbook, or type its path where no picker can open.
func (p *Program) chooseFile(ctx context.Context) (string, error) {
	path, err := p.pick(ctx)
	if errors.Is(err, errNoPicker) {
		for path, err = "", nil; path == "" && err == nil; {
			path, err = p.ask(ctx, "Full path of the file to import: ")
		}
		path = expandHome(strings.Trim(domain.Strip(path), `"`))
	}
	if err == nil && path == "" {
		err = &domain.ValidationError{Message: "No import file selected."}
	}
	return path, err
}

// openPicker returns the chosen path, which is empty when the user cancelled.
func openPicker(ctx context.Context) (string, error) {
	// A picker on another computer or without a desktop would wait for a user who cannot see it.
	if os.Getenv("SSH_CONNECTION") != "" ||
		runtime.GOOS != "windows" && runtime.GOOS != "darwin" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return "", errNoPicker
	}
	var patterns []string
	for _, extension := range importer.Extensions {
		patterns = append(patterns, "*"+extension)
	}
	path, err := zenity.SelectFile(
		zenity.Context(ctx), zenity.Title("Choose a file to import"),
		zenity.FileFilters{{Name: "Record Tree data", Patterns: patterns, CaseFold: true}, {Name: "All files", Patterns: []string{"*"}}},
	)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, zenity.ErrCanceled):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("%w: %w", errNoPicker, err)
	}
	return path, nil
}

// expandHome replaces a leading ~, which nobody else does for a typed path.
func expandHome(path string) string {
	rest, ok := strings.CutPrefix(path, "~")
	if !ok || rest != "" && !os.IsPathSeparator(rest[0]) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, rest)
}

// ask shows a question and returns the line that the user enters.
func (p *Program) ask(ctx context.Context, question string) (string, error) {
	if _, err := io.WriteString(p.Stdout, question); err != nil {
		return "", err
	}
	type answer struct {
		line string
		err  error
	}
	answers := make(chan answer, 1)
	// Reading cannot be interrupted. After an interrupt, the program ends without the answer.
	go func() {
		line, err := p.input.ReadString('\n')
		answers <- answer{line, err}
	}()
	select {
	case <-ctx.Done():
		fmt.Fprintln(p.Stdout)
		return "", ctx.Err()
	case got := <-answers:
		if got.err != nil && got.line == "" {
			fmt.Fprintln(p.Stdout)
			return "", errAborted
		}
		return strings.TrimRight(got.line, "\r\n"), nil
	}
}

// progressLine shows the progress of an import in one line of a terminal.
type progressLine struct {
	out   io.Writer
	width int // 0 when out is not a terminal, which then shows nothing.
	shown int // Length of the text on the screen.
}

func (l *progressLine) show(progress domain.ImportProgress) {
	text := progress.Phase
	if progress.TotalRows != nil && *progress.TotalRows > 0 {
		text += fmt.Sprintf(" %d/%d (%d%%)", progress.CompletedRows, *progress.TotalRows, 100*progress.CompletedRows / *progress.TotalRows)
	}
	l.write(text)
}

func (l *progressLine) clear() { l.write("") }

func (l *progressLine) write(text string) {
	if l.width == 0 || l.shown == 0 && text == "" || len(text) >= l.width {
		return
	}
	// Spaces cover the rest of a longer text.
	fmt.Fprintf(l.out, "\r%-*s\r%s", l.shown, text, text)
	l.shown = len(text)
}
