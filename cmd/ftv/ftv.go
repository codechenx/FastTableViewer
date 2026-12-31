package main

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/rivo/tview"
	"github.com/spf13/cobra"
)

// errNoInput means neither a file argument nor piped input was supplied.
var errNoInput = errors.New("no input")

const (
	// progressRefreshInterval is how often the loading readout is repainted.
	progressRefreshInterval = 20 * time.Millisecond

	// measureEveryTicks is how many refresh ticks pass between re-measuring
	// the columns while rows stream in.
	measureEveryTicks = 25
)

func main() {
	initView()
	args.setDefault()
	RootCmd := &cobra.Command{
		SilenceErrors: true,
		Use:           "ftv {File_Name}",
		Version:       "0.9.3",
		Short:         "Fast table viewer for delimited files and Excel workbooks in terminal",
		Run:           runViewer,
	}

	RootCmd.Flags().StringVarP(&args.Sep, "separator", "s", "", "Delimiter/separator character (use \\t for tab)")
	RootCmd.Flags().StringVar(&args.Sheet, "sheet", "", "Excel sheet to open first, by name or number")
	RootCmd.Flags().IntVarP(&args.NLine, "lines", "n", 0, "Display only first N lines")
	RootCmd.Flags().StringSliceVar(&args.SkipSymbol, "skip-prefix", []string{}, "Skip lines starting with prefix (comma-separated)")
	RootCmd.Flags().IntVar(&args.SkipNum, "skip-lines", 0, "Skip first N lines")
	RootCmd.Flags().IntSliceVar(&args.ShowNum, "columns", []int{}, "Initially show only specified columns (comma-separated)")
	RootCmd.Flags().IntSliceVar(&args.HideNum, "hide-columns", []int{}, "Initially hide specified columns (comma-separated)")
	RootCmd.Flags().IntVarP(&args.Header, "freeze", "f", 0, "Freeze mode: -1=none, 0=row+col, 1=row only, 2=col only")
	RootCmd.Flags().BoolVar(&args.Strict, "strict", false, "Strict mode: fail on missing/inconsistent data")
	RootCmd.Flags().BoolVar(&args.AsyncLoad, "async", true, "Progressive rendering while loading")
	RootCmd.Flags().SortFlags = false
	err := RootCmd.Execute()
	fatalError(err)
}

// runViewer is the one startup path: resolve where the rows come from, load
// them, then show them. Whether loading is progressive is a choice about when
// to draw, not a second way to load.
func runViewer(cmd *cobra.Command, cmdargs []string) {
	fatalError(checkColumnSelection(args.ShowNum, args.HideNum))
	input, piped, err := resolveInput(cmdargs)
	var intake Intake
	if err == nil {
		sheets = input
		intake, err = sheets.active().prepare()
	}
	if errors.Is(err, errNoInput) {
		stopView()
		_ = cmd.Help()
		return
	}
	if err != nil {
		stopView()
		if errors.Is(err, os.ErrNotExist) {
			fmt.Printf("⚠️  File not found: %q\n", cmdargs[0])
		} else {
			fmt.Printf("⚠️  Cannot access input: %q\n", err.Error())
		}
		os.Exit(1)
	}

	if piped {
		args.FileName = "From Shell Pipe"
	} else {
		args.FileName = intake.Source.Name
	}

	start := sheets.active()
	view = start.view
	if args.AsyncLoad {
		loadProgressively(start, intake, piped)
		return
	}
	loadAndShow(start, intake, piped)
}

// resolveInput decides where rows come from: the named file, or standard input
// when something was piped in.
func resolveInput(cmdargs []string) (*sheetSet, bool, error) {
	info, err := os.Stdin.Stat()
	if err != nil {
		return nil, false, err
	}

	// A character device on stdin means nothing was piped in, so a file
	// argument is required.
	if info.Mode()&os.ModeCharDevice != 0 {
		if len(cmdargs) < 1 {
			return nil, false, errNoInput
		}
		input, err := openInput(cmdargs[0], args.Sheet)
		return input, false, err
	}

	if args.Sheet != "" {
		return nil, false, errors.New("--sheet only applies to an Excel workbook, which cannot be piped in")
	}
	return singleSheet(pipeSource(os.Stdin)), true, nil
}

// applyFreezeMode maps the --freeze flag onto the frozen row and column counts.
// It runs before loading so that type detection and strict-mode messages see
// the header the user asked for.
func applyFreezeMode(b *Buffer, mode int) {
	rows, cols := 1, 1
	switch mode {
	case -1:
		rows, cols = 0, 0
	case 1:
		rows, cols = 1, 0
	case 2:
		rows, cols = 0, 1
	}

	b.mu.Lock()
	b.rowFreeze, b.colFreeze = rows, cols
	b.mu.Unlock()
}

// loadAndShow loads everything, reporting progress to the console, then draws.
func loadAndShow(s *sheet, intake Intake, piped bool) {
	buf := s.view.Original()
	console := newProgressTracker(intake.Source.Size, true)
	intake.OnProgress = func(rows int, loaded, total int64) {
		s.progress.Set(rows, loaded, total)
		console.update(rows, loaded)
	}

	err := intake.Into(buf)
	s.progress.Finish()
	console.finish()
	fatalError(err)
	fatalError(validateLoadedColumns(buf))

	if exitIfEmpty(buf, piped) {
		return
	}
	fatalError(drawUI())
	runApp()
}

// loadProgressively draws as soon as the first rows land and refreshes while
// the rest arrive.
func loadProgressively(s *sheet, intake Intake, piped bool) {
	buf := s.view.Original()
	userMovedCursor = false

	ready := make(chan struct{}, 1)
	done := make(chan error, 1)
	var first sync.Once

	intake.OnProgress = func(rows int, loaded, total int64) {
		s.progress.Set(rows, loaded, total)
		first.Do(func() { ready <- struct{}{} })
	}

	go func() { done <- intake.Into(buf) }()

	// Wait for something to draw, or for a load that failed or finished first.
	select {
	case <-ready:
	case err := <-done:
		s.progress.Finish()
		fatalError(err)
		fatalError(validateLoadedColumns(buf))
		if exitIfEmpty(buf, piped) {
			return
		}
		fatalError(drawUI())
		runApp()
		return
	}

	if exitIfEmpty(buf, piped) {
		return
	}
	statusMessage = s.status()
	fatalError(drawUI())

	go refreshWhileLoading(app, s, done, func(err error) {
		// Only the starting sheet answers to --columns, and only its failure
		// leaves nothing to show.
		if err == nil {
			err = validateLoadedColumns(buf)
		}
		fatalError(err)
	})
	runApp()
}

// refreshWhileLoading keeps a sheet's readout current until its load finishes.
// It runs beside the event loop, so everything it reads of the viewer's state
// is read inside a queued update, which changes the screen only while that
// sheet is on it. finished, when set, sees the outcome first.
func refreshWhileLoading(app *tview.Application, s *sheet, done <-chan error, finished func(error)) {
	ticker := time.NewTicker(progressRefreshInterval)
	defer ticker.Stop()

	tick := 0
	for {
		select {
		case err := <-done:
			if finished != nil {
				finished(err)
			}
			app.QueueUpdateDraw(func() {
				s.progress.Finish()
				if err != nil {
					failSheet(s, err)
				} else if sheets.active() == s {
					showLoaded(s)
				}
			})
			return

		case <-ticker.C:
			tick++
			app.QueueUpdateDraw(func() {
				if sheets.active() == s {
					showLoading(s, tick)
				}
			})
		}
	}
}

// showLoading repaints the readout while rows arrive.
func showLoading(s *sheet, tick int) {
	// Widen columns to fit as longer values arrive, rather than leaving them
	// at whatever the first batch happened to need. A sheet comes on screen
	// before it has any rows, so measure as soon as it does.
	if tick%measureEveryTicks == 0 || len(view.layouts) == 0 {
		view.MeasureColumns()
		fileNameStr = buildFileInfoStr()
	}
	keepTopInView()

	rows, loaded, total, _ := s.progress.Snapshot()
	updateFooterWithStatus(buildLoadingStatus(rows, loaded, total, tick))
}

// keepTopInView holds the cursor and the scroll at the first row until the user
// moves. Setting the offset matters even when it is already zero: a table first
// painted with rows to spare otherwise follows its end as more arrive.
func keepTopInView() {
	if userMovedCursor {
		return
	}
	if row, col := bufferTable.GetSelection(); row != 0 {
		bufferTable.Select(0, col)
	}
	_, colOffset := bufferTable.GetOffset()
	bufferTable.SetOffset(0, colOffset)
}

// showLoaded repaints once every row is in. Column widths and types are only
// knowable now, and the table was measured as soon as the first batch landed.
func showLoaded(s *sheet) {
	keepTopInView()
	view.MeasureColumns()
	fileNameStr = buildFileInfoStr()

	row, col := bufferTable.GetSelection()
	view.SetCursorColumn(view.SourceColumn(col))
	cursorPosStr = buildCursorPosStr(row, col)
	updateFooterWithStatus(s.status())
}

// exitIfEmpty reports whether there is nothing to show, having said so.
func exitIfEmpty(b *Buffer, piped bool) bool {
	b.mu.RLock()
	rowLen, rowFreeze := b.rowLen, b.rowFreeze
	b.mu.RUnlock()

	if rowLen > 0 && rowLen-rowFreeze > 0 {
		return false
	}
	// An empty sheet is no reason to leave a workbook that has others.
	if len(sheets.list) > 1 {
		return false
	}

	stopView()
	switch {
	case piped && rowLen == 0:
		fmt.Println("⚠️  No data received from pipe (empty input)")
	case piped:
		fmt.Println("⚠️  No data received from pipe (only header, no data rows)")
	case rowLen == 0:
		fmt.Println("⚠️  File is empty (no rows)")
	default:
		fmt.Println("⚠️  File is empty (only header, no data rows)")
	}
	os.Exit(0)
	return true
}

// runApp starts the event loop unless the process is under test.
func runApp() {
	if debug {
		return
	}
	if err := app.SetRoot(UI, true).SetFocus(UI).Run(); err != nil {
		// The screen never came up — there is no terminal, for instance when
		// output is redirected. Asking tview to stop it would panic inside
		// tcell on a half-built screen, so report and leave directly.
		fmt.Fprintf(os.Stderr, "⚠️  Cannot start the terminal UI: %s\n", err)
		os.Exit(1)
	}
}
