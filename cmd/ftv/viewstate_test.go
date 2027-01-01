package main

import (
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

// viewOf returns a view over rows, the first being the header, as a finished
// load leaves it.
func viewOf(t *testing.T, rows ...[]string) *ViewState {
	t.Helper()
	b, err := createNewBufferWithData(rows, false)
	if err != nil {
		t.Fatal(err)
	}
	b.detectAllColumnTypes()
	return NewViewState(b)
}

// applyFilter applies a filter that is not itself under test.
func applyFilter(t *testing.T, v *ViewState, col int, spec FilterOptions) {
	t.Helper()
	if _, _, err := v.ApplyFilter(col, spec); err != nil {
		t.Error(err)
	}
}

// searchFor runs a search that is not itself under test.
func searchFor(t *testing.T, v *ViewState, spec MatchSpec) {
	t.Helper()
	if _, err := v.Search(spec); err != nil {
		t.Error(err)
	}
}

// shownFileColumns lists the file columns on screen, left to right.
func shownFileColumns(v *ViewState) []int {
	_, count := v.Dims()
	columns := make([]int, count)
	for col := range columns {
		columns[col] = v.FileColumn(col)
	}
	return columns
}

// allMatches lists the matches in the order that n visits them.
func allMatches(v *ViewState) []SearchResult {
	matches := []SearchResult{}
	for range v.MatchCount() {
		match, _ := v.CurrentMatch()
		matches = append(matches, match)
		v.NextMatch()
	}
	return matches
}

func TestViewState_ColumnValues(t *testing.T) {
	v := viewOf(t, []string{"name", "n"}, []string{"a", "1"}, []string{"b", "2"}, []string{"ab", "3"})
	if got, want := v.ColumnValues(1), numbers(1, 3); !reflect.DeepEqual(got, want) {
		t.Errorf("values = %v, want %v", got, want)
	}
	if _, kept, err := v.ApplyFilter(0, FilterOptions{Query: "a"}); !kept || err != nil {
		t.Fatalf("the filter was not kept: %v", err)
	}
	if got, want := v.ColumnValues(1), []string{"1", "3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("values under a filter = %v, want %v", got, want)
	}
	for _, col := range []int{-1, 2} {
		if got := v.ColumnValues(col); got != nil {
			t.Errorf("column %d does not exist, and has values %v", col, got)
		}
	}
}

// Whatever is asked about a column that is not on screen gets an answer that
// says so, and whatever is done to one does nothing.
func TestViewState_MissingColumn(t *testing.T) {
	v := viewOf(t, []string{"n"}, []string{"2"}, []string{"1"})
	for _, col := range []int{-1, 1, 99} {
		v.SortBy(col, false)
		if _, removed := v.CycleColType(col); removed {
			t.Errorf("column %d: changing its type removed a filter", col)
		}
		if _, limited := v.ToggleWrap(col); limited {
			t.Errorf("column %d was given a width limit", col)
		}
		if _, kept, err := v.ApplyFilter(col, FilterOptions{Query: "1"}); kept || err != nil {
			t.Errorf("column %d was filtered (err %v)", col, err)
		}
		if v.ClearFilter(col) {
			t.Errorf("column %d had a filter to clear", col)
		}
		if err := v.HideColumn(col); err != nil {
			t.Errorf("column %d: %v", col, err)
		}
		if name := v.ColumnName(col); name != "" {
			t.Errorf("column %d is called %q", col, name)
		}
		if _, ok := v.Cell(1, col); ok {
			t.Errorf("column %d has a cell", col)
		}
	}
	if got, want := v.ColumnValues(0), []string{"2", "1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the table became %v, want %v", got, want)
	}
}

// Every method takes the column as it is on screen, whatever is hidden.
func TestViewState_ColumnsAreScreenColumns(t *testing.T) {
	v := viewOf(t, []string{"id", "secret", "score"}, []string{"1", "x", "20"}, []string{"2", "y", "10"}, []string{"3", "z", "15"})
	if err := v.HideColumn(1); err != nil {
		t.Fatal(err)
	}
	if got := v.FileColumn(1); got != 2 {
		t.Fatalf("file column = %d, want 2", got)
	}
	if got := v.ColumnName(1); got != "score" {
		t.Errorf("name = %q", got)
	}
	v.SortBy(1, false)
	if got, want := v.ColumnValues(1), []string{"10", "15", "20"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sorted = %v, want %v", got, want)
	}
	if _, kept, _ := v.ApplyFilter(1, FilterOptions{Query: "10", Operator: opGT}); !kept {
		t.Error("the filter was not kept")
	}
	if _, there := v.FilterAt(1); !there || v.DataRows() != 2 {
		t.Errorf("the filter left %d rows, want 2", v.DataRows())
	}
	v.ToggleWrap(1)
	if err := v.SetColumnVisibility([]bool{true, true, true}); err != nil {
		t.Fatal(err)
	}
	if _, there := v.FilterAt(2); !there {
		t.Error("the filter did not follow its column")
	}
	if _, limited := v.ColumnWidth(2); !limited {
		t.Error("the width limit did not follow its column")
	}
	if got := v.ColType(2); got != colTypeFloat {
		t.Errorf("the type did not follow its column: %s", type2name(got))
	}
}

func TestViewState_BadPatternChangesNothing(t *testing.T) {
	v := viewOf(t, []string{"name"}, []string{"pear"}, []string{"fig"}, []string{"peach"})
	bad := MatchSpec{Query: "[a", Operator: opRegex}
	if _, kept, err := v.ApplyFilter(0, FilterOptions{Query: "pea"}); !kept || err != nil {
		t.Fatalf("setup: %v", err)
	}
	if found, err := v.Search(MatchSpec{Query: "pear"}); found != 1 || err != nil {
		t.Fatalf("setup: %d matches, %v", found, err)
	}
	if _, _, err := v.ApplyFilter(0, bad); err == nil || err.Error() != "missing closing ] in [a" {
		t.Errorf("the filter's error is %v", err)
	}
	if _, err := v.Search(bad); err == nil || err.Error() != "missing closing ] in [a" {
		t.Errorf("the search's error is %v", err)
	}
	if v.DataRows() != 2 || v.MatchCount() != 1 || v.SearchSpec().Query != "pear" {
		t.Errorf("%d rows, %d matches for %q", v.DataRows(), v.MatchCount(), v.SearchSpec().Query)
	}
}

// checkView works out from scratch what should be on screen, and compares.
func checkView(t *testing.T, v *ViewState) {
	t.Helper()
	rows, _ := v.Dims()

	// The rows are those of the table that pass every filter, in its order.
	want := [][]string{}
	v.table.withRows(func(all [][]string) {
		for i, row := range all[:v.taken] {
			keep := true
			for _, f := range v.filters {
				m, err := CompileMatcher(f.spec, v.table.getColType(f.col))
				if err != nil {
					t.Fatal(err)
				}
				keep = keep && m.MatchCell(cellAt(row, f.col))
			}
			if i == 0 || keep {
				want = append(want, row)
			}
		}
	})
	got := [][]string{}
	v.withRows(func(shown [][]string) { got = append(got, shown...) })
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%d rows on screen, want %d\ngot  %q\nwant %q", len(got), len(want), got, want)
	}

	// The matches are the cells on screen that match, down each column in turn.
	matches := []SearchResult{}
	if v.Searching() {
		m, _ := CompileMatcher(v.SearchSpec(), colTypeStr)
		for col, file := range shownFileColumns(v) {
			for row := range want {
				if m.MatchCell(cellAt(want[row], file)) {
					matches = append(matches, SearchResult{Row: row, Col: col})
				}
			}
		}
	}
	if v.MatchCount() != len(matches) {
		t.Fatalf("%d matches, want %d", v.MatchCount(), len(matches))
	}
	match, there := v.CurrentMatch()
	if there != (len(matches) > 0) || there && matches[v.MatchIndex()-1] != match {
		t.Fatalf("the current match is %v, number %d of %v", match, v.MatchIndex(), matches)
	}

	if row, col := v.Cursor(); row < 0 || row >= max(rows, 1) || col < 0 || col >= max(len(shownFileColumns(v)), 1) {
		t.Fatalf("the cursor is at %d, %d, of %d rows", row, col, rows)
	}
}

// However rows, filters, sorts, searches, types and columns are mixed while a
// table loads, the view must come out as if worked out from scratch.
func TestViewState_StaysCorrectThroughAnyMixture(t *testing.T) {
	words := []string{"ant", "bee", "1", "2", "10", "25", "3.5", "", "NA", "2024-01-02", "2023-05-06", "1,200"}
	for seed := range int64(400) {
		r := rand.New(rand.NewSource(seed))
		word := func() string { return words[r.Intn(len(words))] }
		numeric := r.Intn(2) == 0 // one column may settle as a number

		b := createNewBuffer()
		if r.Intn(2) == 0 {
			b.pad = "" // rows stay as short as they come, as a workbook's do
		}
		v := NewViewState(b)
		table := v.BeginLoad()
		arrive := func(count int) {
			for range count {
				row := make([]string, 1+r.Intn(4))
				for c := range row {
					row[c] = word()
				}
				if numeric {
					row[0] = I2S(r.Intn(40))
				}
				if err := table.contAppendSli(row, false); err != nil {
					t.Fatal(err)
				}
			}
			v.RowsArrived()
		}
		if err := table.contAppendSli([]string{"a", "b"}, false); err != nil {
			t.Fatal(err)
		}
		v.RowsArrived()

		act := func() {
			_, cols := v.Dims()
			col := r.Intn(cols + 1) // one past the end now and then
			switch r.Intn(9) {
			case 0, 1:
				_, _, _ = v.ApplyFilter(col, FilterOptions{Query: word(), Operator: matchOperators[r.Intn(len(matchOperators))]})
			case 2:
				v.ClearFilter(col)
			case 3:
				v.SortBy(col, r.Intn(2) == 0)
			case 4:
				v.CycleColType(col)
			case 5:
				_, _ = v.Search(MatchSpec{Query: word()})
			case 6:
				_ = v.HideColumn(col)
			case 7:
				shown := make([]bool, len(v.FileColumns()))
				for i := range shown {
					shown[i] = r.Intn(3) > 0
				}
				_ = v.SetColumnVisibility(shown)
			case 8:
				v.NextMatch()
				rows, _ := v.Dims()
				v.SetCursor(r.Intn(rows), min(col, cols-1))
			}
		}

		for range 30 {
			if r.Intn(3) == 0 {
				arrive(r.Intn(12))
			} else {
				act()
			}
			checkView(t, v)
		}
		v.EndLoad()
		checkView(t, v)
		if data, _ := table.dims(); data > 1 && v.DataRows() == 0 {
			t.Fatalf("seed %d: a filter that matches nothing outlived the load", seed)
		}
		if v.sorted != nil {
			before := slices.Clone(tableColumn(table, v.sorted.col))
			table.SortBy(v.sorted.col, v.sorted.desc)
			if !reflect.DeepEqual(before, tableColumn(table, v.sorted.col)) {
				t.Fatalf("seed %d: the rows are not sorted", seed)
			}
		}
		for range 10 {
			act()
			checkView(t, v)
		}
		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}
}
