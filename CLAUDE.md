# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Toolchain

`go` is **not on the default PATH**. The Go toolchain is provisioned by [pixi](https://pixi.sh) (`pixi.toml`, go 1.25.4). Prefix commands with `pixi run`, or call `./.pixi/envs/default/bin/go` directly.

```sh
pixi run go build -o ftv .          # build
pixi run go test ./...              # all tests (~10s, 251 test funcs)
pixi run go test -race ./...        # what `make test` runs
pixi run go test -run TestIntake_PreservesRowOrder -v ./...   # single test
pixi run go build -o ftv ./cmd/ftv   # the command is not at the module root
pixi run go vet ./...
pixi run gofmt -l .                 # must print nothing
```

`make build|test|check|clean|install|snapshot` wrap the same thing but call bare `go`, so they need pixi's env active (`pixi shell`) or a system Go. `make lint` requires `golangci-lint`, which is not installed locally — CI (`.github/workflows/linter.yml`) runs it on every push.

CI tests Go 1.24 and 1.25, matching the `go 1.24.0` that `go.mod` declares. The matrix used to also name 1.21–1.23; those jobs passed only because `setup-go@v5` let the toolchain quietly download 1.24 and test on that, so they never exercised an older release. `setup-go@v6` sets `GOTOOLCHAIN=local`, which turns that into an honest failure. **The floor is 1.24** — don't hold back a 1.22 or 1.23 feature.

`golangci-lint` is pinned in `.github/workflows/linter.yml` rather than tracking `latest`: the action's own "latest" resolved to 1.64.8, which cannot read a Go 1.24+ standard library's export data and failed every run with `export data version 4 is greater than maximum supported version 2`, reporting every stdlib import as unresolved. Run it locally with the same version before blaming the code. Coverage upload steps are `continue-on-error`, so a third-party outage cannot fail the build.

Test fixtures live in `data/test/` at the repository root (reached from tests as `../../data/test/`) (CSV, TSV, gzip, pipe-delimited, quoted, ragged, empty, header-only). Prefer adding a fixture there over constructing files in test code.

## Architecture

One `package main` in `cmd/ftv/`, ~7k lines across 20 non-test files, no subpackages. The command lives in a subdirectory for one reason: `go install` names a binary after its directory, so this is what makes `go install …/cmd/ftv@latest` produce `ftv` rather than `FastTableViewer`. Work flows through five modules, each with a small interface and the complexity behind it.

```
ftv.go ──► Intake ──► Buffer ◄── ViewState ◄── ui.go
(CLI)    (intake.go)  (buffer.go)  (viewstate.go)    │
             │            │            │             └─ bufferContent
          Source       ColumnType    Matcher            (content.go)
       (io.go adapters) (coltype.go) (match.go)
```

### Intake — loading (`intake.go`)

**One load path.** `Intake{Source, Config, OnProgress}.Into(buffer)` is the only way data enters. Progressive rendering is the `OnProgress` callback, not a second implementation: `ftv.go`'s `loadProgressively` runs `Into` in a goroutine and refreshes on a 20 ms ticker, while `loadAndShow` passes a console printer and blocks. Do not add a parallel loader — the four that used to exist drifted from each other.

- **`Source`** is the seam, with adapters `openFileSource` (handles `.gz`, owns and closes the handle), `pipeSource` and `workbook.source`; tests add another via `loadReaderInto`. `Source.Name` supplies the extension hint and is empty for streams.
- **A `Source` supplies either text or cells.** With `Cells` set, `Into` takes `loadCells` instead of `loadText`: no lines, no separator. Type detection and the final report are shared. `loadCells` also sets `Buffer.pad` to blank, ignores `Strict`, and drops blank rows above the header while keeping later gaps. `SkipLines` counts blank rows too, so that its numbers are the ones Excel shows.
- **`IntakeConfig`** is an immutable snapshot built by `Args.intakeConfig()`. Intake never writes to it, so loading twice behaves identically.
- **Parsing preserves input order.** Lines are batched (`intakeBatchSize`), parsed in parallel across up to 8 workers, then appended in input order. The previous pipeline fed a worker pool and appended in *completion* order, scrambling most rows of every file — `TestIntake_PreservesRowOrder*` guards against regressing this.
- **Separator resolution:** explicit `Config.Sep` → `.csv`/`.tsv` suffix → `sepDetect` over the first 10 surviving lines → error. The suffix counts in any case and before `.gz`, and is a hint: if the header has none of that separator and another common one divides every sampled line alike, `sepFromHint` takes that one, because Excel writes semicolons where decimals take a comma. `sepDetecor.sepDetect` in `sepDector.go` (the typo is in both the filename and the type) is deep: `[]string → rune` over ~200 lines of scored heuristics.
- **Detection is deliberately tolerant, and must stay that way** (issue #25). It counts separators *outside* quotes, skips blank lines, draws candidates from every sampled line rather than only the first, and scores on how much of the sample agrees on a column count. Requiring every line to agree exactly meant one quoted separator, one hand-pasted column or one blank line rejected every candidate and the file would not open. The guard against guessing is that a separator must recur across lines, not that it must be perfectly regular.
- **A list of single values has no separator.** When every line is one number, date or time, `isList` keeps `3.14` and `2024-01-02` whole rather than splitting them at their own punctuation.
- `lineFeed` applies the skip rules once for every source, with its own countdown. It reads `scanner.Bytes()` and matches skip prefixes against precomputed `[][]byte`, so filtering a line allocates nothing.
- **A row may span lines, when a quoted field holds line breaks.** `wholeRow` joins them, but only if the field is properly closed within `intakeScanBuffer`. Otherwise the first line is a row by itself, so a stray quote swallows nothing. What closes a field depends on the separator, which is why `sample` settles it first and leaves the lines to be read again.
- **A stray quote does not take in the rest of its row.** The CSV reader runs an unclosed quoted field on over the separators after it. `withoutStrayQuotes` reads a row again that came out shorter than the header, and splits it plainly if its quotes are broken and that gives the width of the header.
- **Loading is sensitive to work per line.** `quoteWatch` exists so that a file without quotes is not searched for them line by line, and `splitFieldsInto` has to stay small enough to inline: one more branch in it cost 10% of a load. Time a large file, such as 1.5M rows, after changing either.
- **A batch costs a handful of allocations, not one per row.** Lines accumulate as bytes and become a single string per batch, from which each line and then each field is a substring; each worker carves its rows' `[]string` from one block. Rows come back with `cap == len` deliberately, so widening one (`resizeColUnsafe` padding a short row) reallocates instead of writing over the next row's storage. Changing this is how you reintroduce 1.2M allocations per load.
- **Progress is reported on a clock as well as per N rows**, and a partial batch is flushed when a report is due. A row-count trigger alone goes silent on a slow stream — a pipe delivering fewer rows than the interval never reports, and never renders, until its producer closes.

### Workbook — Excel files (`xlsx.go`, `xlsx_format.go`)

`openWorkbook` lists the worksheets and `source(i)` turns one into a `Source`. Built on `archive/zip` and `encoding/xml` rather than a library, on measurement: `excelize` took 15 s to read 300k rows × 10 columns as formatted text (this takes about 2 s), and its fast raw mode cannot tell a date from a number; `xlsxreader` ignores the 1904 date system and so shows such dates four years out.

- **Never show a wrong value quietly.** `RawToken` does not match tags up, so a sheet cut off between rows reads cleanly to EOF; only seeing `</sheetData>` proves it whole, and a `</c>` is only believed after a `<c>`. A text index that is out of range is an error, not the bare index.
- **The number format decides what a number is.** `parseCellStyle` classifies a format once, and `cellStyle.render` emits dates in a layout `dateFormats` knows and everything else as its underlying value, so that `$1,204.50` and `12.5%` sort and summarise as numbers.
- Shared text and styles load on the first `Cells` call, which runs in the loading goroutine, so opening a sheet never stalls the event loop.
- **`isWorkbook` checks contents for `.xls`**, because tab-separated text is often given that name and must keep opening.

### Sheets — which table is on screen (`sheets.go`)

Every input is a `sheetSet`; a text file or a pipe is a set of one, so there is a single startup path. Each `sheet` owns its `ViewState`, which holds its cursor, and its `LoadProgress`, and `switchSheet` repoints the global `view`. A sheet loads on first visit and is then kept.

- Like `ViewState`, `sheets` belongs to the event loop. `refreshWhileLoading` runs beside it, so it touches viewer state only inside queued updates. It tells its sheet's `ViewState` about new rows whether or not that sheet is on screen, and repaints only while it is.
- A failed load clears the sheet's `view`, so choosing it again retries, and goes back to the sheet the user came from or any other that is loaded. With none, it is fatal. `failSheet` decides this on the event loop, for the starting sheet too.
- Show a sheet's error with `foot.showNotice`, not `foot.say`: an error can be long, and a message said during a load gives way to the progress. Anything to report about a sheet that is off screen goes in its `news`, which is said when it is back.
- An empty sheet has no column under the cursor, so `keyWorksNow` passes only `?` and `q` there, and the sheet keys are handled before it. It also keeps `f` and `r` working when a filter has left nothing, and says what is missing while the columns asked for are still to come.

### Buffer — the table (`buffer.go`)

`Buffer` holds `cont [][]string` plus per-column types and freeze counts. **Every method takes the lock it needs**, so the loading goroutine and the tview event loop can both hold one; callers never need to know which operations are concurrency-safe. Keep it that way when adding methods, and never call one locked method from inside another (`sync.RWMutex` is not reentrant — read fields directly instead, as `SortBy` does). `withRows` lends the rows out under the lock, so what it is given must not call back into the buffer.

`SortBy(col, desc)` is the only sort entry point. It looks up the column's type and orders accordingly, parsing each cell once, so nothing outside switches on type. A value that is missing or does not parse goes last in both directions. A text column holding nothing but clock times is ordered by time, because text order puts `160:00:00` before `96:30:00`.

**A row may be shorter than the table.** Text rows are padded with `NaN`, but a workbook's are stored as short as the file has them: padding them let one value in a sheet's last column take over a gigabyte. Read a cell through `cellAt`, which gives a missing one as blank.

`appendRows` takes the lock once for a whole batch and `reserveRows` sizes the row index up front from the source's size; `contAppendSli` remains for single rows. Taking the write lock per row, and letting the index grow by appending, together accounted for most of a large load's cost.

### ViewState — what is on screen (`viewstate.go`, `columns.go`)

Owns the filters, the sort, the search and its matches, which columns are shown and how wide, and the cursor. Every change goes through one of its methods and leaves all of that in step, so the table, the highlighting and the footer cannot disagree. The raw table is handed out only by `BeginLoad`, for a load to fill.

- **Every column argument is a screen column**, counted from the left among those shown. File columns appear only as numbers and names for the user (`FileColumn`, `FileColumns`, `SetColumnVisibility`), and callers never convert. A screen column that is not there has no name, no values and no effect, so nothing needs to check first. Inside, everything is keyed by file column.
- **Rows reach the screen only through `RowsArrived`**, which the refresh calls on every tick, and `EndLoad` after the last. `RowsArrived` costs only the new rows: it filters and searches those, and guesses types again each time the table has doubled. `EndLoad` settles what could not be known sooner: final types, the sort, and a filter that matched nothing.
- **Derived state is recomputed, never patched.** `refilter` and `searchAgain` start over, and are cheap enough to (about 20 ms and 90 ms on 1.5M rows). Sorting is not (up to a second), which is why rows that arrive under a sort wait at the bottom until `EndLoad`.
- **A filter holds rows of the table, not copies**, and a sort orders the whole table, shown or not. That is why removing a filter does not undo a sort.
- A filter matching nothing is discarded rather than blanking the view, except during a load, when the rows it would match may be still to come.
- `keepPlace` wraps a change the user did not ask for and puts the cursor and the current match back on their rows. After one the user did ask for, `rowsMoved` leaves the cursor where it is on screen and starts the matches from the first.
- **Reached only from the tview event loop** (key handlers and `QueueUpdateDraw` callbacks), never from the loading goroutine, so it carries no lock of its own.
- `TestViewState_StaysCorrectThroughAnyMixture` mixes every operation at random with arriving rows and compares with a from-scratch answer. Add a new operation to it.

`drawUI()` deliberately takes **no buffer parameter**. It used to, and that parameter went on naming the old rows after a filter replaced them. Ask `view` instead, and don't reintroduce a local named `b` in `ui.go`.

### ColumnType — interpretation (`coltype.go`)

`colTypeStr|colTypeFloat|colTypeDate`, with one registry entry per type in `columnTypes` carrying its display name and its parser. Detection, ordering and filter comparisons all go through that same parser, so they cannot disagree.

- `parseNumeric` and `parseDate` are the single authorities; `isNumericValue`/`parseNumericValueFast`/`isDateValue`/`parseDateValueFast` are thin views on them.
- **A date column is read one way throughout.** `03/04/2024` fits both orders, so `Buffer.dateType` lets the first value that fits only one settle it, and `colTypeDayFirst` is the day-first parser under the same name, "Date". It looks at the whole column rather than the sample, but stops at the first value that settles it or is written without slashes.
- `isMissing` is the one list of spellings that carry no value, whatever their capitals. `NaN` has to be on it: it would parse as a number, and nothing orders against it.
- `dateFormats` is the one layout table. `parseDate`'s fast-path guard admits separators *or* letters, so month-name layouts stay eligible.
- Commas must form valid thousands groups (`1,234.56` parses, `1,2,3` does not); underscores are free-form digit separators.
- Detection samples (≤100 rows: all; otherwise first 50 + middle 25 + last 25), needs 90% agreement, and prefers `detectionOrder` (Date before Number). `t` walks `typeCycle`, and `chooseColType` records the choice so that detection leaves it alone.

Adding a type means adding one registry entry plus its place in `detectionOrder`/`typeCycle`.

### Matcher — "does this cell match" (`match.go`)

`CompileMatcher(spec, colType)` compiles a `MatchSpec` once; `MatchCell` answers per cell. Both search and filter, in `viewstate.go`, use it, so case folding and regex semantics are defined in one place. `FilterOptions` is a type alias of `MatchSpec` — a filter *is* a match spec.

Comparison operators (`>`, `<`, `>=`, `<=`) use the column type's parser, so date columns compare dates and a cell carrying no value never satisfies a comparison. On a string column they fall back to a text contains. An invalid pattern is an error, not a silent empty result: the form stays open and says what is wrong with it.

### Stats (`stats.go`)

`summarise(values, colType)` is the whole interface: it returns a `columnSummary`, the rows of the panel's table and its plot as text. It replaced two types whose methods had to be called in order.

- **Numbers are read with `parseNumeric`**, never another parser. The statistics used the `stats` package's own, which counted `1,234` as missing and let the `NaN` that pads a short row turn the mean and the sum into `NaN`.
- `ranked` is the one frequency ordering, ties broken by value so runs agree, and `calculateMode` breaks ties the same way.
- Both plots are horizontal bars drawn by `barChart`, bounded by `chartWidth` so they fit the panel's pane on a standard terminal, and the bars give way to long labels and counts. Cut a text label, never a number: `binLabels` uses an exponent instead. A line through the values, as asciigraph drew, says nothing about a frequency distribution.
- `formatStat` keeps whole numbers whole rather than reporting a minimum of "25.0000", and keeps four digits of a small one rather than reporting zero. `summariseNumbers` therefore clears what rounding leaves of a sum or a deviation that is really zero.

A dialog sizes itself with `panelHeight` and pads with `backdrop()` rather than `nil`: a nil Flex item paints nothing, so the table showed through around a panel.

### Footer — the writing around the table (`footer.go`)

Callers say what happened, with `foot.say`, and nothing else. The file, the counts, the cursor, the progress and the filter line above the table are worked out from the sheet on screen each time it is painted, in `framedTable.Draw`, so there is nothing to keep up to date. Don't build or store any of them elsewhere: three cached strings used to go stale and had to be passed to every call.

- **`layout` decides the text for a width and a time, and draws nothing**, so a test needs no screen. `fit` lists what is spared as space runs out: first the hints, then the hidden-column count, the progress bar, the column's name and type, and last the end of the message. The parts are set out as one line, because three texts aligned left, centre and right paint over each other.
- **A message said during a load lasts `messageTime` or until the next key**, then the progress returns. Once loaded it stays until the next message. `userActed` must come before whatever a key does, or it would clear the message that key gives.
- Colour text with `paint`. `escapeMarkup` ends the colour at the first bracket, which is fine only where the surrounding text has the default one.
- The progress is a determinate bar when the source's size is known, and a spinner with a row tally when it is not (a stream or a `.gz`, where no honest percentage exists).

### UI (`ui.go`)

`drawUI()` runs once after the first rows land and wires everything: it builds `bufferTable` and installs one large `SetInputCapture` closure holding every key binding, plus mouse and selection handlers. Search and filter modals are built inline there.

**The table is virtual.** `bufferContent` in `content.go` implements tview's `TableContent`, so cells are built only as they are painted, and it is the single place header styling, zebra striping, match highlighting, filter markers, alignment and truncation are decided. The palette lives in one `var` block at the top of that file.

Column width and alignment come from `ViewState.Layout`. Widths are measured from the header and up to `measureRows` values, and alignment follows the column's type: a column asks for the width its content needs, numbers and dates align right, and only a column truncated by `maxColumnWidth` takes a share of leftover width. tview hands that share out without saying how much it is, so `paintedWidth` works it out to cut the text in the right place. Widths are in screen cells (`cellWidth`), never characters: Chinese, Japanese and Korean ones take two. Every column used to get an equal share, so a two-character number sat in a seventeen-character field. **Measurement has to be repeated as rows arrive** — `drawUI` runs as soon as the first batch lands, so measuring only there sizes every column from about ten rows; `RowsArrived` measures until it has a full sample, and `EndLoad` once more. There is deliberately no full-table painter: materialising every cell cost roughly 1.7KB per row, so a 48MB file needed about 2GB and a third of a second per repaint, and the UI could not keep up with a load. Nothing needs to repaint after a state change — tview redraws after each event and pulls what it needs.

`placeCursor` puts the table's cursor where the view has it on each tick, and until the user moves it holds both the cursor and the scroll offset at the top.

`dataTable` wraps the table to paint it, and paints again when the first paint shows something to put right, since only then is it known which rows and columns fit. `Widen` makes room for a value longer than those measured, which running numbers soon are. A column cut by the edge of the window aligns left, because tview drops the *start* of what aligns right, and `123456789` read `89…`. The frozen column is let go if it leaves no room for the cursor's. It also selects the cursor's cell and sets the offset on every paint: tview keeps the cursor on screen only on the paint that follows a move, and otherwise follows the end of a table last painted with its end on screen.

**Clicks need care, since a click moves the focus and with it the keys.** The main page ignores the mouse while a dialog is open, and the statistics panel ignores clicks around itself. In the table, a click on no cell arrives as row or column -1 and is dropped, and a second quick click arrives as a double click and is treated as a single one.

`init.go` holds what is left at package level: the tview handles, `sheets`, `view`, `args`, `debug`, `foot`, and the input state for recognising `gg` (a timestamp, checked on the event loop — the flag it replaced was cleared by a timer goroutine).

## Testing conventions

Table-driven subtests throughout, plus `regression_test.go`, which holds one test per defect fixed during the module work, grouped by the module it belongs to. When fixing a bug here, add its case there.

- Fixtures are reached as `../../data/test/…`, because tests run with the working directory set to `cmd/ftv/` while `data/test/` stays at the repository root.
- `createNewBufferWithData` returns an independent buffer. It used to assign the package-level one, so fixtures clobbered each other.
- `ftv_test.go` invokes `main()` for real. It passes because stdin is a character device under `go test` (terminal or `/dev/null`), so it hits the no-args help branch. Piping into `go test` sends it down the pipe loader instead. The `debug` global that guards `app.Run()` and `fatalError`'s `os.Exit(1)` is declared but never set true, so `fatalError` will terminate the test binary.
- `sheets_test.go`'s `startViewer` runs the real event loop on a simulated screen: `press` sends keys, `waitFor` polls, `text` returns what is painted. Use it for anything that depends on loading or switching.
- `xlsx_test.go`'s `writeWorkbook` zips hand-written parts, for damaged or unusual files. `data/test/workbook.xlsx` and `values.xlsx` were generated with `excelize`, so they are not our own idea of the format.
- Beyond that the TUI has little test coverage. To check it by hand, drive the built binary through a pty (`python3 -c` with the `pty` module), set a window size, then send keys.

## Known remaining rough edges

Deliberately left alone; don't treat them as accidents:

- Symbols referenced only by their own tests: `selectBySearch`, `resizeCol`, `usefulInfo`, `S2F`, `uniqueChar`, `allIntItemEqual`.
- `lineFeed.next` keeps a `line == "\n"` check that can never fire, because `bufio.ScanLines` strips the newline. Genuinely blank lines therefore become rows. Preserved to avoid silently changing output; remove it only as a deliberate behaviour change.
- `sepDetecor` is a stateless empty struct, so its methods could be plain functions.

## Release

goreleaser (`.goreleaser.yml`) on tag push, targeting AUR, deb/rpm and PKGBUILD. Homebrew is **not** automated — `codechenx/homebrew-tap` is edited by hand, which is how its digest once drifted out of sync with the published asset (issue #24). The snap is built by snapcraft.io from this repo's `main`, not by goreleaser.

### The command is `ftv`

**The installed binary is always named `ftv`, never `FastTableViewer`.** The project is called FastTableViewer; the command is `ftv`. Nothing a user runs, and nothing inside a release artifact, should carry the project name.

Go fights this: the main package sits at the module root, so `go build` and `go install` name the binary after the last element of the module path. Each packaging path therefore states the name explicitly, and all of them must keep agreeing:

| Path | How `ftv` is enforced |
| --- | --- |
| `go install`, `go build` | the command directory is named `ftv` — this is why it is not at the module root |
| `make build` | `go build -o ftv ./cmd/ftv` |
| release archives, deb, rpm, AUR | `builds[].binary: ftv` and `main: ./cmd/ftv` in `.goreleaser.yml` |
| snap | nothing — the snapcraft `go` plugin's `go install ./...` names it after the directory |
| Homebrew | `bin.install "ftv"` in `codechenx/homebrew-tap` |

Two things to remember:

- **The install command carries the command path:** `go install github.com/codechenx/FastTableViewer/cmd/ftv@latest`. The bare module path has no main package and will not install.
- **Release archives built before v0.9.1 hold `FastTableViewer`.** The Homebrew formula therefore has to match the release it points at; getting that wrong breaks `brew install` silently until someone reports it, as #24 shows.

`make version` rewrites the version across `ftv.go`, `README.md`, `snap/snapcraft.yaml` and `PKGBUILD` — the only sanctioned way to bump, since the version is hardcoded in `main`'s cobra command.

## Agent skills

### Issue tracker

Issues live in GitHub Issues at `codechenx/FastTableViewer`, via the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

The five canonical roles, each label string equal to its name. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `CONTEXT.md` plus `docs/adr/` at the repo root. See `docs/agents/domain.md`.
