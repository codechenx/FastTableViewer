# Excel workbook support

Status: approved and implemented 2026-12-31, revised after review 2027-01-01

Items marked **(call)** are proposals made while writing this up. Everything
else was requested or agreed.

## Intent

Open an Excel workbook in `ftv` the way a CSV opens, and move between its sheets
without leaving the viewer. Moving between sheets is frequent, so it has to be
quick and must not lose your place.

## Goals

- `ftv report.xlsx` opens with the same sorting, filtering, search, statistics,
  column picker and row viewer as a CSV.
- Switch sheets from the keyboard. Each sheet keeps its own state.
- A large sheet appears progressively, as a large CSV does.
- Dates sort and filter as dates, numbers as numbers.

## Non-goals

- Editing, or evaluating formulas. The result Excel last saved is shown.
- `.xls`, `.xlsb`, password-protected files. Each gets a clear error.
- Workbooks through a pipe, or gzipped workbooks.
- Colours, fonts, charts, images, comments.
- Searching or filtering across sheets.

## Anti-goals

- Showing a wrong value without saying so. A date four years out is worse than
  an error.
- Making CSV loading slower or changing what it shows.
- A second load path. `Intake.Into` stays the only way data enters a `Buffer`.

## Approaches

### Loading sheets (chosen by the user: 1)

1. **Load on first visit, then keep.** Opens as fast as the first sheet, and
   returning is instant with state intact. Needs load progress tracked per sheet.
2. Load everything at startup. Every switch is instant, but time and memory go
   on sheets that may never be opened.
3. Keep one sheet, reload on switch. Least memory, but waits every time and
   loses filters and position.

### Reading the file (call: C)

`excelize` was proposed first. Measuring it changed the recommendation.
The test sheet had 300,000 rows by 10 columns, 3 million cells.

| | Time | Dates | New dependency |
| --- | --- | --- | --- |
| A. `excelize` v2.10.1, formatted | 14.6–15.2 s | right, after rewriting styles in memory | yes, plus 6 or more indirect |
| A. `excelize` v2.10.1, raw | 3.2–3.5 s | indistinguishable from numbers when streaming | same |
| B. `xlsxreader` v1.2.8 | 3.1 s | **wrong by four years** in workbooks using the 1904 date system | yes |
| C. own reader on `archive/zip` and `encoding/xml` | 1.8 s, tokenising only | under our control | none |

C's figure comes from a probe that splits cells but does not resolve shared
strings or styles. The finished reader takes 2.1 s on the same sheet.

C costs a new file we maintain, estimated at 300–400 lines, and any unusual
workbook it misreads is ours to fix. In return it is the fastest, it adds no
dependency to the AUR, deb, rpm, snap and Homebrew builds, and values are read
exactly as described below.

## Behaviour

### Screen

With more than one sheet, a strip sits above the footer:

```
 Region   │    Sales │ Date
 North    │   1204.5 │ 2024-10-17
 South    │      987 │ 2024-10-18
        Summary   [Q1]   Q2   Q3   Lookup         2/5
 report.xlsx  240×3 · 0 hidden · ? help     All Done     Region · Num
```

If the names do not fit, the strip shows those around the current sheet. A CSV
or a single-sheet workbook shows no strip.

### Keys

| Key | Action |
| --- | --- |
| `Tab` / `Shift-Tab` | next / previous sheet, wrapping |
| `o` | list of sheets; `j`/`k` move, Enter opens, Esc or `q` cancels |

All three are unused today, and do nothing when there is only one sheet.

### Switching

- Each sheet keeps its filters, search, sort, column types, hidden columns,
  width limits, cursor and scroll position.
- The first visit loads with the usual progress readout. The total is known, so
  it is a percentage bar.
- Leaving a sheet mid-load lets it finish in the background. Its progress never
  appears on another sheet.
- A sheet that fails to load reports the error in the footer and leaves you
  where you were. Selecting it again retries. The error has the whole footer
  until a key or a click. If no other sheet is loaded, ftv prints the error and
  exits. **(call)**
- An empty sheet says so. Only switching, help and quit work there. **(call)**
- Hidden sheets are skipped by `Tab` and the strip. `o` lists them marked
  `(hidden)`, and they can be opened from there. **(call)**
- Chart sheets hold no cells and are not listed. **(call)**

### Flags

- `--sheet NAME|NUMBER` picks the starting sheet; the default is the first
  visible one. Names ignore case and win over numbers, which count from 1. An
  unknown sheet is an error that lists the names. With a non-workbook, it is an
  error.
- `--lines`, `--skip-lines`, `--skip-prefix` and `--freeze` apply to every
  sheet. For `--skip-prefix`, the first cell is tested. `--skip-lines` counts
  from Excel's row 1, blank rows included. **(call)**
- `--columns` and `--hide-columns` apply to the starting sheet only, because
  other sheets may not have those columns. **(call)**
- `--async=false` affects the starting sheet only. **(call)**
- `--separator` and `--strict` have no effect: cells are already separate, and
  Excel does not record trailing blanks. **(call)**

### Values

| In Excel | In ftv |
| --- | --- |
| date | `2024-10-17` |
| date and time | `2024-10-17 15:30:00` |
| time or duration | `15:30:00`, `36:00:00` |
| time formatted with fractions of a second | `00:01:23.46`, to the millisecond |
| `$1,204.50`, `(33.25)`, `12.5%` | `1204.5`, `-33.25`, `0.125` **(call)** |
| number formatted `00000` | `00501`, zeros kept |
| TRUE / FALSE | `TRUE` / `FALSE` |
| `#N/A` and other errors | as written |
| formula | its saved result; blank if the file has none |
| merged cells | value in the top-left cell, the rest blank |

- Numbers show their underlying value because `$1,204.50` and `12.5%` do not
  parse as numbers in ftv, so they would sort as text and get no numeric
  statistics. They are rounded to 15 significant digits, as Excel does, so
  `0.1+0.2` shows `0.3`.
- Both the 1900 and 1904 date systems are honoured.
- Blank rows before the first content are dropped, so the header is found.
  Later gaps stay as blank rows, and trailing blank rows are dropped. **(call)**
- Missing cells are blank, not the `NaN` a ragged CSV is padded with.
- A line break inside a cell shows as a space in the table and as a real line
  break in the row viewer. **(call)**

### Errors

- `.xls` and `.xlsb`: unsupported, save as `.xlsx`. Text that is merely named
  `.xls` still opens, as it did before.
- `.xlsx` with an OLE header: password-protected, or an old `.xls` renamed.
- Not a workbook, or damaged: names the file and the part that failed.

## Structure

- **Workbook reader (`xlsx.go`, new).** Opens the file, lists sheets with name
  and hidden flag, and gives a `Source` per sheet. Zip parts, relationships,
  shared strings, styles and date systems stay private to it. Shared strings and
  styles are read once, on first need. Sheets may load concurrently.
- **Intake.** `Source` gains an optional way to supply rows already split into
  cells. `Into` uses it in place of line scanning and separator detection. Row
  limits, skips, batching, progress and type detection are shared by both.
- **Buffer.** The value that pads short rows becomes a property of the buffer:
  `NaN` as now for text, blank for workbooks.
- **Sheet set (new).** Holds one `ViewState` per visited sheet with its cursor,
  scroll offset, load progress and error. Switching saves the position,
  repoints `view`, and restores. Like `ViewState`, it is touched only from the
  event loop.
- **Load refresh.** `refreshWhileLoading` and `loadProgress` read globals today.
  They become per sheet, and repaint only when their sheet is on screen.

The file stays open until exit, since sheets are read on demand.

## Constraints

- Go 1.24 floor; no new dependency.
- Files may be untrusted. Rows past 1,048,576 or columns past 16,384 (Excel's
  own limits) are errors. Sheet names are escaped like cell text. Decompressed
  size is not capped, which matches `.gz` today.

## Known limits

- One stray value in a far-right column leaves thousands of empty columns to
  scroll through. Rows are stored only as wide as the file has them, so it costs
  little memory.
- Shared strings must be read before the first row can show, so a text-heavy
  workbook takes longer to appear than a CSV of the same size.

## Testing

- Small `.xlsx` fixtures in `data/test/`: several sheets, one hidden, one empty;
  each row of the values table; gaps; 1904 dates; rich, inline and shared text.
- Table-driven tests for reading, sheet lookup, flags and errors.
- Sheet set tests: state survives a round trip, a background load does not touch
  the visible sheet, a failed load can be retried. Run with `-race`.
- Existing CSV tests pass unchanged.
- By hand through a pty, since `go test` cannot reach `drawUI`: switch, switch
  mid-load, open an empty sheet, overflow the strip.
- Repeat the 300,000-row timing on the finished reader and report it.

## Documentation

README (formats, flag, keys, values), the `?` help text, and `CLAUDE.md`
(architecture, new files).

## Left to the builder

Names and types, batch sizes, strip styling within the existing palette, and
how fixtures are generated.
