# Excel Workbook Support Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Open `.xlsx`/`.xlsm` workbooks in ftv and switch between sheets, each keeping its own state.

**Architecture:** A private workbook reader (`xlsx.go`) turns each sheet into a `Source` that supplies rows already split into cells. `Intake.Into` consumes either kind of source. A `sheetSet` holds one `ViewState` per visited sheet, and switching repoints the global `view`. A text file is a set of one sheet, so there is one startup path.

**Tech Stack:** Go 1.24, standard library (`archive/zip`, `encoding/xml`), tview/tcell as already used.

**Spec:** `docs/superpowers/specs/2026-12-31-excel-support-design.md`

## Global Constraints

- Go 1.24 floor; no new dependency.
- `Intake.Into` stays the only way data enters a `Buffer`.
- CSV behaviour and speed unchanged; existing tests pass unmodified.
- Rows past 1,048,576 or columns past 16,384 are errors.
- Sheet names go through `escapeMarkup`.
- `view` and `sheets` are touched only from the event loop once it is running.
- Run Go as `./.pixi/envs/default/bin/go` from the repository root.
- Commit only once the user asks for it, as one change on a branch.

## Review Focus

1. A text file named `.xls` (a common TSV export) opens today and must still open; only an OLE file is rejected. (Task 1)
2. A sheet cut off mid-way must be an error, never a silently shorter table. (Task 1)
3. A cell stored as `_x000D_` or with rich or phonetic text shows clean text, not escapes or duplicated readings. (Task 1)
4. Statistics, sort, Enter or `G` on an empty sheet must not crash (`getCol(-1)` panics today). (Task 4)
5. A sheet finishing its load while another is on screen must not change what is shown. (Task 4)

---

### Task 1: Workbook reader

**Files:**
- Create: `cmd/ftv/xlsx.go`, `cmd/ftv/xlsx_format.go`, `cmd/ftv/xlsx_test.go`
- Create: `data/test/workbook.xlsx`, `data/test/values.xlsx`
- Modify: `cmd/ftv/intake.go` (the `Source.Cells` field only)

**Interfaces:**
- Produces:
  - `Source.Cells func() (row []string, consumed int64, err error)`: nil for text; returns `io.EOF` after the last row. A blank row is empty, not nil-terminated.
  - `openWorkbook(fn string) (*workbook, error)`, `(*workbook).source(i int) (Source, error)`, `(*workbook).Close() error`, field `sheets []sheetInfo{name string; hidden bool; part string}`
  - `isWorkbook(fn string) (bool, error)`: true for a workbook to open; an error for `.xlsb`, an OLE `.xls`, or `.xlsx`/`.xlsm` that is OLE or not a zip; false otherwise.
  - `parseCellStyle(id int, code string) cellStyle`, `(cellStyle).render(raw string, date1904 bool) string`

- [ ] **Step 1: Write failing tests** for number rendering:

| format | raw | want |
| --- | --- | --- |
| General | `0.30000000000000004` | `0.3` |
| General | `1234567890123450` | `1234567890123450` |
| `$#,##0.00` | `1204.5` | `1204.5` |
| `0.0%` | `0.125` | `0.125` |
| `00000` | `501` | `00501` |
| `m/d/yy` | `45582` | `2024-10-17` |
| id 22 | `45582.645833333336` | `2024-10-17 15:30:00` |
| `yyyy-mm-dd hh:mm` | `45582` | `2024-10-17 00:00:00` |
| `h:mm AM/PM` | `0.5` | `12:00:00` |
| `[h]:mm` | `1.5` | `36:00:00` |
| `[$-409]mmmm d, yyyy;@` | `45582` | `2024-10-17` |
| `[Red]0.00` | `7` | `7` |
| `"day" 0` | `7` | `7` |
| `m/d/yy`, 1904 | `1000` | `1906-09-27` |
| `m/d/yy` | `59` / `61` | `1900-02-28` / `1900-03-01` |
| `m/d/yy` | `-1` | `-1` |

- [ ] **Step 2: Write failing reader tests** using a helper `writeWorkbook(t, parts map[string]string) string` that zips given XML parts. Cover: sheet order and hidden flag; chart sheets omitted; shared, rich (runs joined), phonetic (`rPh` ignored), inline and `str` text; `_x000D_` decoded; booleans; `#N/A`; a formula's saved value; a gap row emitted blank and trailing blank rows dropped; a cell with no `r` attribute; part names differing in case; absolute relationship targets. Errors: a sheet ending before `</sheetData>`, a shared index out of range, row 1048577, column 16385.
- [ ] **Step 3: Write failing `isWorkbook` tests:** text named `.xls` → false, nil; OLE bytes named `.xls` → error containing `.xlsx`; OLE bytes named `.xlsx` → error containing `password`; text named `.xlsx` → error; `.XLSX` zip → true.
- [ ] **Step 4: Run** `go test -run 'Xlsx|CellStyle|IsWorkbook' ./cmd/ftv` — expect compile failure.
- [ ] **Step 5: Implement.** Stream the sheet with `xml.Decoder.RawToken` over a counting reader, which supplies `consumed`; the part's uncompressed size is `Source.Size`. Shared strings and styles load once through `sync.OnceValues`, on the first `Cells` call so the event loop never waits. After `</sheetData>`, drain the part so zip verifies its checksum. Hold blank rows back until a later row has content.
- [ ] **Step 6: Run** the same command — expect PASS.
- [ ] **Step 7: Cross-check** against `excelize` in raw mode, in scratch, over the workbooks shipped in the excelize and xlsxreader test folders: same sheets, same row counts, same text cells. Explain every difference.

### Task 2: Intake and Buffer accept split rows

**Files:**
- Modify: `cmd/ftv/intake.go`, `cmd/ftv/buffer.go`
- Test: `cmd/ftv/xlsx_test.go`

**Interfaces:**
- Consumes: `Source.Cells`
- Produces: `Buffer.pad string` (`"NaN"` from `createNewBuffer`); `Into` sets it to `""` for a source with `Cells`.

- [ ] **Step 1: Write failing tests:** missing cells are `""`, including when a later row is wider; blank rows before the first content are dropped and later gaps kept; `SkipLines: 1` on title, blank, header leaves the header first; `SkipPrefix` tests the first cell; `MaxLines` stops; `Strict` does not fail; date and numeric columns are detected as `colTypeDate` and `colTypeFloat`; the final progress report has every row.
- [ ] **Step 2: Run** `go test -run Workbook ./cmd/ftv` — expect FAIL.
- [ ] **Step 3: Implement** `(*intakeState).loadCells() error` beside the text path, which becomes `loadText`. Both end in the shared type detection and final report. The first batch holds at least `intakeDetectLines` rows or the whole sheet, because a caller seeing only a header would exit as empty.
- [ ] **Step 4: Run** `go test -race ./...` — expect PASS.

### Task 3: Sheet set and startup

**Files:**
- Create: `cmd/ftv/sheets.go`, `cmd/ftv/sheets_test.go`
- Modify: `cmd/ftv/ftv.go`, `cmd/ftv/init.go`, `cmd/ftv/args.go`

**Interfaces:**
- Consumes: Task 1's reader, `Source`
- Produces:
  - `type sheet struct { name string; hidden bool; open func() (Source, error); view *ViewState; progress LoadProgress; ... }`
  - `type sheetSet struct { list []*sheet; current int; close func() error }`
  - `openInput(fn, want string) (*sheetSet, error)`, `findSheet(list []*sheet, want string) (int, error)`
  - `(*sheetSet).active() *sheet`, `(*sheetSet).step(delta int) int` (skips hidden, wraps)
  - globals: `sheets *sheetSet` replaces `loadProgress`; `Args.Sheet string`

- [ ] **Step 1: Write failing tests** for `findSheet`: `""` → first visible; case-insensitive name; a sheet named `2` wins over position 2; number; unknown → error naming every sheet. `openInput` on a CSV with a sheet name → error. `step` skips hidden sheets and wraps.
- [ ] **Step 2: Run** `go test -run 'Sheet|OpenInput' ./cmd/ftv` — expect compile failure.
- [ ] **Step 3: Implement**, add `--sheet`, and make `loadAndShow`, `loadProgressively` and `refreshWhileLoading` take the `*sheet` they load. `exitIfEmpty` does not exit when the set has more than one sheet.
- [ ] **Step 4: Run** `go test -race ./...` — expect PASS.

### Task 4: Switching, strip and sheet list

**Files:**
- Modify: `cmd/ftv/sheets.go`, `cmd/ftv/ui.go`, `cmd/ftv/content.go`
- Test: `cmd/ftv/sheets_test.go`

**Interfaces:**
- Consumes: Task 3's `sheetSet`
- Produces: `switchSheet(i int)`, `showSheetPicker()`, `sheetStrip(set *sheetSet, width int) string`

- [ ] **Step 1: Write failing tests** driving `drawUI` as `regression_test.go` does: filter, sort, hide a column and move on sheet 1, go to sheet 2 and back, and find all of it unchanged; finishing a background load leaves `view`, the cursor and footer alone; a sheet whose load fails returns to the previous sheet with the error in the footer, and a second visit retries; every bound key on an empty sheet does not panic; `Tab` and `o` do nothing with one sheet; `sheetStrip` always contains the current sheet at widths 20, 40 and 200 and escapes `[`.
- [ ] **Step 2: Run** `go test -run Sheet ./cmd/ftv` — expect FAIL.
- [ ] **Step 3: Implement.** The strip is a one-row `tview.Box` with a draw function, placed under the table inside the frame, so it follows the terminal width. On an empty sheet, only the sheet keys, `?` and `q` pass. `GetCell` shows a line break as a space.
- [ ] **Step 4: Run** `go test -race ./...` — expect PASS.

### Task 5: Documentation and end-to-end proof

**Files:** `README.md`, `CLAUDE.md`, `cmd/ftv/utils.go` (help text)

- [ ] **Step 1:** Document formats, `--sheet`, `Tab`/`Shift-Tab`/`o`, how values are shown, and limits. Add the reader and sheet set to `CLAUDE.md`'s architecture.
- [ ] **Step 2:** Run `go vet ./...`, `gofmt -l .` (prints nothing) and `go test -race ./...`.
- [ ] **Step 3:** Through a pty, on the built binary: open, switch, switch mid-load, empty sheet, narrow terminal, `--sheet`, and a CSV for comparison.
- [ ] **Step 4:** Time the 300,000-row workbook, and a CSV load before and after.
