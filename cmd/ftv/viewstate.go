package main

import (
	"slices"
	"sort"
)

// ViewState owns everything the viewer knows about what is on screen: the rows
// that pass the filters and their order, the search and its matches, which
// columns are shown and how wide, and where the cursor is.
//
// Every change goes through one of its methods, and each leaves all of that in
// step. That includes changes the user did not make: a load calls RowsArrived
// as rows come in and EndLoad after the last, and nothing else need be told.
//
// Columns are screen columns, counted from the left among those shown. Only
// what lists or names every column deals in file columns. A screen column that
// is not there, as when the requested ones have yet to arrive, has no name, no
// values and no effect.
//
// It is reached only from the tview event loop (key handlers and
// QueueUpdateDraw callbacks), never from the loading goroutine, which fills the
// table directly and is safe because the Buffer guards itself.
type ViewState struct {
	table *Buffer // every row, in the order of the last sort
	taken int     // how many of them the view has taken in; any more are not on screen yet

	loading bool // rows are still to come
	typedAt int  // how many rows there were when types were last guessed

	filters  []columnFilter // in the order they were applied
	filtered [][]string     // the rows that pass, header included; the table itself when there are none
	examined int            // how many of the table's rows the filters have seen

	sorted *columnSort // nil until the first sort

	search   MatchSpec
	matcher  Matcher
	matches  [][]int // for each file column, the rows that match, in order
	searched int     // how many of the rows on screen the search has seen
	current  *SearchResult

	shown     []int        // file columns on screen, left to right
	hidden    map[int]bool // by file column
	requested []int        // what --columns asked for, which may still be to come
	fileCols  int          // how many columns shown and hidden account for

	wrapped  map[int]int    // width limit set with 'W', by file column
	layouts  []columnLayout // by file column
	measured int            // how many rows the layouts were measured from

	cursorRow, cursorCol int
}

// columnFilter is a filter on one file column. Its matcher was compiled for the
// type the column had at the time.
type columnFilter struct {
	col     int
	spec    FilterOptions
	as      ColumnType
	matcher Matcher
}

// columnSort is the sort in force, on a file column of the type it had.
type columnSort struct {
	col  int
	desc bool
	as   ColumnType
}

// columnLayout is how the table paints one column: how wide it naturally wants
// to be, which way its values align, and whether it absorbs leftover width.
type columnLayout struct {
	width      int
	rightAlign bool
	expand     int
}

const (
	// defaultWrapWidth is the width a limited column is held to.
	defaultWrapWidth = 50

	// Bounds for a measured column, and how many rows are sampled to measure.
	minColumnWidth = 3
	maxColumnWidth = 48
	measureRows    = 250
)

// NewViewState returns a view over b with nothing filtered and nothing found.
func NewViewState(b *Buffer) *ViewState {
	v := &ViewState{table: b, hidden: map[int]bool{}, wrapped: map[int]int{}}
	v.RowsArrived()
	return v
}

// ============================================================
// Loading
// ============================================================

// BeginLoad hands over the table for a load to fill. Until EndLoad, a filter
// may match nothing, because the rows it would match may be still to come.
func (v *ViewState) BeginLoad() *Buffer {
	v.loading = true
	return v.table
}

// Loading reports whether rows are still to come.
func (v *ViewState) Loading() bool { return v.loading }

// RowsArrived takes in whatever the load has added since the last call. The
// cost is that of the new rows alone, so it can be called on every repaint.
func (v *ViewState) RowsArrived() {
	rows, cols := v.table.dims()
	v.taken = rows
	grew := v.growColumns(cols)
	if grew {
		// The table has replaced its rows with wider ones, in the same places.
		v.refilter()
		v.searchAgain(v.current)
	} else {
		v.filterNewRows()
		v.searchNewRows()
	}

	if v.guessTypes() && v.filtersAreStale() {
		v.keepPlace(v.refilter)
	}
	// Later rows do not change what the first ones were measured to need.
	if shown, _ := v.Dims(); grew || v.measured < min(shown, v.headerRows()+measureRows) {
		v.measureColumns()
	}
}

// EndLoad settles the view once every row is in: types are final, the sort
// covers the rows that came after it, and a filter that matched nothing after
// all is removed. It returns how many were.
func (v *ViewState) EndLoad() (removed int) {
	v.loading = false
	v.RowsArrived()
	// The loader has done this too, but a guess made from fewer rows may have
	// landed after it.
	v.table.detectAllColumnTypes()

	if v.sorted != nil || v.Filtered() {
		v.keepPlace(func() {
			if v.sorted != nil {
				v.sortTable()
			}
			v.refilter()
			removed = v.removeEmptyFilters()
		})
	}
	v.measureColumns()
	return removed
}

// guessTypes detects types from the rows so far, so that a comparison means the
// same thing during a load as after it. It looks again each time the rows have
// doubled, and reports whether it did.
func (v *ViewState) guessTypes() bool {
	if !v.loading || v.taken == 0 || v.taken < 2*v.typedAt {
		return false
	}
	v.typedAt = v.taken
	v.table.detectAllColumnTypes()
	return true
}

// ============================================================
// Rows
// ============================================================

// withRows runs f on the rows on screen, the header included, while the load
// cannot change them.
func (v *ViewState) withRows(f func(rows [][]string)) {
	v.table.withRows(func(rows [][]string) {
		if v.Filtered() {
			f(v.filtered)
		} else {
			f(rows[:v.taken])
		}
	})
}

// Dims returns how many rows, the header included, and columns are on screen.
func (v *ViewState) Dims() (rows, cols int) {
	v.withRows(func(r [][]string) { rows = len(r) })
	return rows, len(v.shown)
}

// Freeze returns how many rows and columns stay in place while scrolling.
func (v *ViewState) Freeze() (rows, cols int) { return v.table.freeze() }

func (v *ViewState) headerRows() int {
	rows, _ := v.table.freeze()
	return rows
}

// DataRows returns the number of rows on screen without the header.
func (v *ViewState) DataRows() int {
	rows, _ := v.Dims()
	return max(rows-v.headerRows(), 0)
}

// TotalRows returns how many rows there are, filtered out or not, without the
// header.
func (v *ViewState) TotalRows() int { return max(v.taken-v.headerRows(), 0) }

// Cell returns the value at a place on screen, and whether there is such a
// place.
func (v *ViewState) Cell(row, col int) (value string, ok bool) {
	file := v.FileColumn(col)
	v.withRows(func(rows [][]string) {
		if file >= 0 && row >= 0 && row < len(rows) {
			value, ok = cellAt(rows[row], file), true
		}
	})
	return value, ok
}

// ColumnValues returns a column's values on screen, without the header.
func (v *ViewState) ColumnValues(col int) []string {
	file, header := v.FileColumn(col), v.headerRows()
	if file < 0 {
		return nil
	}
	var values []string
	v.withRows(func(rows [][]string) {
		for _, row := range rows[min(header, len(rows)):] {
			values = append(values, cellAt(row, file))
		}
	})
	return values
}

// keepPlace changes the rows on screen and then puts the cursor and the current
// match back on the rows they were on. It is for changes that the user did not
// ask for, or not in so many words.
func (v *ViewState) keepPlace(change func()) {
	match := v.current
	var cursorWas, matchWas []string
	v.withRows(func(rows [][]string) {
		if v.cursorRow < len(rows) {
			cursorWas = rows[v.cursorRow]
		}
		if match != nil && match.Row < len(rows) {
			matchWas = rows[match.Row]
		}
	})

	change()

	cursor, moved := v.cursorRow, (*SearchResult)(nil)
	v.withRows(func(rows [][]string) {
		for i, row := range rows {
			if sameRow(row, cursorWas) {
				cursor = i
			}
			if sameRow(row, matchWas) {
				moved = &SearchResult{Row: i, Col: match.Col}
			}
		}
	})
	v.searchAgain(moved)
	v.SetCursor(cursor, v.cursorCol)
	v.clampCursor()
}

// sameRow reports whether two rows are one and the same, not merely alike.
func sameRow(a, b []string) bool {
	return len(a) > 0 && len(b) > 0 && &a[0] == &b[0]
}

// rowsMoved follows a change the user asked for: the matches are found again,
// starting from the first, and the cursor stays where it is on screen.
func (v *ViewState) rowsMoved() {
	v.searchAgain(nil)
	v.clampCursor()
}

// ============================================================
// Filters
// ============================================================

// Filtered reports whether any filter is active.
func (v *ViewState) Filtered() bool { return len(v.filters) > 0 }

// FilterCount returns how many columns are filtered.
func (v *ViewState) FilterCount() int { return len(v.filters) }

// FilterAt returns the filter on one column, if there is one.
func (v *ViewState) FilterAt(col int) (FilterOptions, bool) {
	return v.filterOn(v.FileColumn(col))
}

func (v *ViewState) filterOn(file int) (FilterOptions, bool) {
	for _, f := range v.filters {
		if f.col == file {
			return f.spec, true
		}
	}
	return FilterOptions{}, false
}

// ApplyFilter adds or replaces the filter on one column. It reports the data
// rows that pass, and whether the filter was kept: one that matches nothing is
// not, unless a load may still bring what it matches. A pattern that cannot be
// used is an error, and changes nothing.
func (v *ViewState) ApplyFilter(col int, spec FilterOptions) (rows int, kept bool, err error) {
	file := v.FileColumn(col)
	if file < 0 {
		return 0, false, nil
	}
	as := v.table.getColType(file)
	matcher, err := CompileMatcher(spec, as)
	if err != nil {
		return 0, false, err
	}

	filters, filtered, examined := v.filters, v.filtered, v.examined
	v.filters = append(v.filtersExcept(file), columnFilter{col: file, spec: spec, as: as, matcher: matcher})
	v.refilter()
	rows = v.DataRows()
	if rows == 0 && !v.loading {
		v.filters, v.filtered, v.examined = filters, filtered, examined
		return 0, false, nil
	}
	v.rowsMoved()
	return rows, true, nil
}

// ClearFilter removes one column's filter. It reports whether there was one.
func (v *ViewState) ClearFilter(col int) bool {
	file := v.FileColumn(col)
	if _, there := v.filterOn(file); !there {
		return false
	}
	v.filters = v.filtersExcept(file)
	v.refilter()
	v.rowsMoved()
	return true
}

func (v *ViewState) filtersExcept(file int) []columnFilter {
	return slices.DeleteFunc(slices.Clone(v.filters), func(f columnFilter) bool { return f.col == file })
}

// removeEmptyFilters removes filters, the latest first, until some row passes.
func (v *ViewState) removeEmptyFilters() (removed int) {
	for v.Filtered() && v.DataRows() == 0 {
		v.filters = v.filters[:len(v.filters)-1]
		v.refilter()
		removed++
	}
	return removed
}

// filtersAreStale reports whether a filtered column has changed type since its
// filter was compiled.
func (v *ViewState) filtersAreStale() bool {
	return slices.ContainsFunc(v.filters, func(f columnFilter) bool { return f.as != v.table.getColType(f.col) })
}

// refilter holds every row against the filters again, reading each column as
// the type it has now.
func (v *ViewState) refilter() {
	v.filters = slices.Clone(v.filters)
	for i := range v.filters {
		f := &v.filters[i]
		if as := v.table.getColType(f.col); as != f.as {
			f.as = as
			f.matcher, _ = CompileMatcher(f.spec, as) // it compiled before, and the type cannot break a pattern
		}
	}
	v.filtered, v.examined = nil, 0
	v.filterNewRows()
}

// filterNewRows holds the rows the filters have not seen against them.
func (v *ViewState) filterNewRows() {
	if !v.Filtered() {
		return
	}
	header := v.headerRows()
	v.table.withRows(func(rows [][]string) {
		for i := v.examined; i < v.taken; i++ {
			if i < header || v.passes(rows[i]) {
				v.filtered = append(v.filtered, rows[i])
			}
		}
		v.examined = v.taken
	})
}

func (v *ViewState) passes(row []string) bool {
	for _, f := range v.filters {
		if !f.matcher.MatchCell(cellAt(row, f.col)) {
			return false
		}
	}
	return true
}

// ============================================================
// Sort
// ============================================================

// SortBy orders the rows by one column. The sort stays in force: it outlives
// any filter, and takes in the rows of a load when that ends. Until then new
// rows go to the bottom, because sorting a large table takes a second.
func (v *ViewState) SortBy(col int, desc bool) {
	file := v.FileColumn(col)
	if file < 0 {
		return
	}
	v.sorted = &columnSort{col: file, desc: desc}
	v.sortTable()
	v.refilter()
	v.rowsMoved()
}

// sortTable sorts every row, shown or not, so that removing a filter does not
// undo the sort.
func (v *ViewState) sortTable() {
	v.sorted.as = v.table.getColType(v.sorted.col)
	v.table.SortBy(v.sorted.col, v.sorted.desc)
}

// ============================================================
// Search
// ============================================================

// Search looks for spec in every cell on screen and returns the number of
// matches. A pattern that cannot be used is an error, and leaves the previous
// search in place.
func (v *ViewState) Search(spec MatchSpec) (found int, err error) {
	matcher, err := CompileMatcher(spec, colTypeStr)
	if err != nil {
		return 0, err
	}
	v.search, v.matcher = spec, matcher
	v.searchAgain(nil)
	return v.MatchCount(), nil
}

// ClearSearch forgets the current search and its matches.
func (v *ViewState) ClearSearch() {
	v.search, v.matcher = MatchSpec{}, Matcher{}
	v.searchAgain(nil)
}

// Searching reports whether a search is active.
func (v *ViewState) Searching() bool { return v.search.Query != "" }

// SearchSpec returns the active search.
func (v *ViewState) SearchSpec() MatchSpec { return v.search }

// searchAgain finds every match from scratch. The current one becomes keep if
// that still matches, and otherwise the first.
func (v *ViewState) searchAgain(keep *SearchResult) {
	v.matches, v.searched, v.current = nil, 0, nil
	if keep != nil && v.Searching() {
		v.current = keep // so that searchNewRows does not pick the first
	}
	v.searchNewRows()
	if v.current != nil && !v.isMatch(v.current.Row, v.current.Col) {
		v.current = v.matchAt(0)
	}
}

// searchNewRows looks through the rows the search has not seen.
func (v *ViewState) searchNewRows() {
	if !v.Searching() {
		return
	}
	// A sheet with one stray value far to the right is nearly all missing
	// cells, so settle once whether those match.
	blanksMatch := v.matcher.MatchCell("")
	found := func(row, file int) {
		for len(v.matches) <= file {
			v.matches = append(v.matches, nil)
		}
		v.matches[file] = append(v.matches[file], row)
	}
	v.withRows(func(rows [][]string) {
		for r := v.searched; r < len(rows); r++ {
			for c, cell := range rows[r] {
				if v.matcher.MatchCell(cell) {
					found(r, c)
				}
			}
			for c := len(rows[r]); blanksMatch && c < v.fileCols; c++ {
				found(r, c)
			}
		}
		v.searched = len(rows)
	})
	if v.current == nil {
		v.current = v.matchAt(0)
	}
}

// matchesIn returns the rows that match in one file column.
func (v *ViewState) matchesIn(file int) []int {
	if file < 0 || file >= len(v.matches) {
		return nil
	}
	return v.matches[file]
}

func (v *ViewState) isMatch(row, file int) bool {
	_, there := slices.BinarySearch(v.matchesIn(file), row)
	return there
}

// matchAt returns the match at a place in the order they are visited: down each
// column on screen in turn.
func (v *ViewState) matchAt(index int) *SearchResult {
	for _, file := range v.shown {
		rows := v.matchesIn(file)
		if index < len(rows) {
			return &SearchResult{Row: rows[index], Col: file}
		}
		index -= len(rows)
	}
	return nil
}

// MatchCount returns how many cells match in the columns on screen.
func (v *ViewState) MatchCount() (count int) {
	for _, file := range v.shown {
		count += len(v.matchesIn(file))
	}
	return count
}

// MatchIndex returns the 1-based position of the current match, or 0 if none.
func (v *ViewState) MatchIndex() int {
	if v.current == nil {
		return 0
	}
	before := 0
	for _, file := range v.shown {
		if file == v.current.Col {
			break
		}
		before += len(v.matchesIn(file))
	}
	return before + sort.SearchInts(v.matchesIn(v.current.Col), v.current.Row) + 1
}

// CurrentMatch returns the current match, if there is one.
func (v *ViewState) CurrentMatch() (SearchResult, bool) {
	if v.current == nil {
		return SearchResult{}, false
	}
	return SearchResult{Row: v.current.Row, Col: v.screenColumn(v.current.Col)}, true
}

// NextMatch advances to the following match, wrapping around.
func (v *ViewState) NextMatch() (SearchResult, bool) { return v.stepMatch(1) }

// PrevMatch steps back to the preceding match, wrapping around.
func (v *ViewState) PrevMatch() (SearchResult, bool) { return v.stepMatch(-1) }

func (v *ViewState) stepMatch(delta int) (SearchResult, bool) {
	if count := v.MatchCount(); v.current != nil && count > 0 {
		v.current = v.matchAt((v.MatchIndex() - 1 + delta + count) % count)
	}
	return v.CurrentMatch()
}

// MatchAt reports whether a cell matches the search, and whether it is the
// current match.
func (v *ViewState) MatchAt(row, col int) (match, current bool) {
	file := v.FileColumn(col)
	if !v.isMatch(row, file) {
		return false, false
	}
	return true, v.current != nil && *v.current == SearchResult{Row: row, Col: file}
}

// ============================================================
// Types
// ============================================================

// ColType returns a column's type.
func (v *ViewState) ColType(col int) ColumnType { return v.table.getColType(v.FileColumn(col)) }

// CycleColType advances a column's type and returns the new one, which
// detection will not change. A filter or sort on the column is applied again
// under the new type, and it reports whether that cost the filter: one that no
// longer matches anything is removed.
func (v *ViewState) CycleColType(col int) (next ColumnType, filterRemoved bool) {
	file := v.FileColumn(col)
	if file < 0 {
		return colTypeStr, false
	}
	next = nextColumnType(v.table.getColType(file))
	v.table.chooseColType(file, next)

	resort := v.sorted != nil && v.sorted.as != v.table.getColType(v.sorted.col)
	if !resort && !v.filtersAreStale() {
		return next, false
	}
	v.keepPlace(func() {
		if resort {
			v.sortTable()
		}
		v.refilter()
		if v.DataRows() == 0 && !v.loading {
			v.filters = v.filtersExcept(file)
			v.refilter()
			filterRemoved = true
		}
	})
	return next, filterRemoved
}

// ============================================================
// Widths
// ============================================================

// ColumnWidth returns a column's width limit, and whether it has one.
func (v *ViewState) ColumnWidth(col int) (int, bool) {
	width, ok := v.wrapped[v.FileColumn(col)]
	return width, ok
}

// ToggleWrap turns a column's width limit on or off. It returns the width in
// force and whether the column is now limited.
func (v *ViewState) ToggleWrap(col int) (int, bool) {
	file := v.FileColumn(col)
	if _, ok := v.wrapped[file]; ok || file < 0 {
		delete(v.wrapped, file)
		return 0, false
	}
	v.wrapped[file] = defaultWrapWidth
	return defaultWrapWidth, true
}

// Layout returns how a column should be painted. An unmeasured column falls
// back to a plain left-aligned column that absorbs leftover width.
func (v *ViewState) Layout(col int) columnLayout {
	file := v.FileColumn(col)
	if file < 0 || file >= len(v.layouts) {
		return columnLayout{width: maxColumnWidth, expand: 1}
	}
	layout := v.layouts[file]
	layout.rightAlign = v.table.getColType(file) != colTypeStr
	return layout
}

// measureColumns sizes every column from its header and a sample of
// its values.
//
// Each column used to be given an equal share of the terminal, so a
// two-character number sat in a seventeen-character field, and every value was
// left-aligned so digits never lined up. A column now asks for the width its
// content needs, numbers and dates align right, and only a column whose content
// was truncated takes a share of the space left over.
func (v *ViewState) measureColumns() {
	header := v.headerRows()
	widths := make([]int, v.fileCols)
	v.withRows(func(rows [][]string) {
		rows = rows[:min(len(rows), header+measureRows)]
		for _, row := range rows {
			for c := 0; c < len(widths) && c < len(row); c++ {
				widths[c] = max(widths[c], cellWidth(oneLine(row[c])))
			}
		}
		v.measured = len(rows)
	})

	v.layouts = make([]columnLayout, len(widths))
	for c, width := range widths {
		v.layouts[c] = layoutFor(width)
	}
}

// layoutFor returns how to paint a column whose widest value has this width.
func layoutFor(width int) columnLayout {
	if width > maxColumnWidth {
		// Only a column that had to be cut short benefits from more room.
		return columnLayout{width: maxColumnWidth, expand: 1}
	}
	return columnLayout{width: max(width, minColumnWidth)}
}

// Widen makes columns as wide as their values in the given rows need, and
// reports whether any was not. A value further down can be longer than all of
// those measured, as the last of a running number is.
func (v *ViewState) Widen(rows, cols []int) bool {
	grew := false
	for _, col := range cols {
		file := v.FileColumn(col)
		if file < 0 || file >= len(v.layouts) || v.layouts[file].expand > 0 {
			continue
		}
		width := 0
		for _, row := range rows {
			text, _ := v.Cell(row, col)
			width = max(width, cellWidth(oneLine(text)))
		}
		if width > v.layouts[file].width {
			v.layouts[file] = layoutFor(width)
			grew = true
		}
	}
	return grew
}

// ============================================================
// Cursor
// ============================================================

// Cursor returns where the cursor is on screen, the header being row 0 when
// there is one.
func (v *ViewState) Cursor() (row, col int) { return v.cursorRow, v.cursorCol }

// SetCursor records where the cursor has moved to.
func (v *ViewState) SetCursor(row, col int) { v.cursorRow, v.cursorCol = row, col }

func (v *ViewState) clampCursor() {
	rows, cols := v.Dims()
	v.cursorRow = max(min(v.cursorRow, rows-1), 0)
	v.cursorCol = max(min(v.cursorCol, cols-1), 0)
}
