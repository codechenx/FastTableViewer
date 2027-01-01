package main

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// ============================================================
// Candidate 01: one intake module
// ============================================================

// Skip rules must apply the same way whatever the source. The file loaders
// guarded skip-lines with an extra "only when -n is set" clause that the pipe
// loaders did not, so --skip-lines was silently ignored for files.
func TestIntake_SkipLinesAppliesToEverySourceWithoutLineLimit(t *testing.T) {
	const data = "junk1\njunk2\nName,Age\nJohn,30\nJane,25\n"
	cfg := IntakeConfig{Sep: ',', SkipLines: 2}

	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	src, err := openFileSource(path)
	if err != nil {
		t.Fatal(err)
	}
	fromFile := createNewBuffer()
	if err := (Intake{Source: src, Config: cfg}).Into(fromFile); err != nil {
		t.Fatal(err)
	}

	fromPipe := createNewBuffer()
	if err := (Intake{Source: pipeSource(strings.NewReader(data)), Config: cfg}).Into(fromPipe); err != nil {
		t.Fatal(err)
	}

	if fromFile.rowLen != 3 {
		t.Errorf("file load kept %d rows, want 3 (skip-lines ignored?)", fromFile.rowLen)
	}
	if fromPipe.rowLen != 3 {
		t.Errorf("pipe load kept %d rows, want 3", fromPipe.rowLen)
	}
	if fromFile.rowLen != fromPipe.rowLen {
		t.Errorf("file kept %d rows but pipe kept %d: skip rules differ by source",
			fromFile.rowLen, fromPipe.rowLen)
	}
	if fromFile.cont[0][0] != "Name" {
		t.Errorf("first row is %v, want the header", fromFile.cont[0])
	}
}

// The loaders decremented SkipNum on the shared Args as they read, so a second
// load in the same process behaved differently from the first.
func TestIntakeConfig_IsNotConsumedByLoading(t *testing.T) {
	const data = "junk1\njunk2\nName,Age\nJohn,30\n"
	cfg := IntakeConfig{Sep: ',', SkipLines: 2}

	first := createNewBuffer()
	if err := (Intake{Source: pipeSource(strings.NewReader(data)), Config: cfg}).Into(first); err != nil {
		t.Fatal(err)
	}

	second := createNewBuffer()
	if err := (Intake{Source: pipeSource(strings.NewReader(data)), Config: cfg}).Into(second); err != nil {
		t.Fatal(err)
	}

	if cfg.SkipLines != 2 {
		t.Errorf("cfg.SkipLines = %d after loading, want 2", cfg.SkipLines)
	}
	if first.rowLen != second.rowLen {
		t.Errorf("first load read %d rows, second read %d: the config was consumed",
			first.rowLen, second.rowLen)
	}
}

// Nothing closed the file handle when a bare scanner was handed out.
func TestIntake_ClosesItsSource(t *testing.T) {
	closed := false
	src := Source{
		Reader: strings.NewReader("a,b\n1,2\n"),
		Close:  func() error { closed = true; return nil },
	}

	if err := (Intake{Source: src}).Into(createNewBuffer()); err != nil {
		t.Fatal(err)
	}
	if !closed {
		t.Error("Intake should close the source it was given")
	}
}

// An unidentifiable separator is an error from every source. The sync loaders
// called fatalError, exiting the process, while the async pair reported it.
func TestIntake_UnidentifiableSeparatorIsAnError(t *testing.T) {
	b := createNewBuffer()
	// A single alphanumeric run offers no separator candidate at all. (A line
	// with spaces would detect space, which is deliberate.)
	err := (Intake{Source: pipeSource(strings.NewReader("justoneword\n"))}).Into(b)
	if err == nil {
		t.Error("expected an error when no separator can be identified")
	}
}

func TestIntake_MaxLinesStopsEarly(t *testing.T) {
	var in strings.Builder
	in.WriteString("idx\n")
	for i := 1; i <= 100; i++ {
		in.WriteString(I2S(i) + "\n")
	}

	b := createNewBuffer()
	cfg := IntakeConfig{Sep: ',', MaxLines: 5}
	if err := (Intake{Source: pipeSource(strings.NewReader(in.String())), Config: cfg}).Into(b); err != nil {
		t.Fatal(err)
	}
	if b.rowLen != 5 {
		t.Errorf("rows = %d, want 5", b.rowLen)
	}
}

// ============================================================
// Candidate 02: the view owns derived state
// ============================================================

// drawUI took a *Buffer parameter that shadowed the package-level one, so
// reassigning it on filter left the footer helpers reading the old buffer: the
// column type used for sorting and the type shown in the footer diverged.
// Going through the view, a type change is visible everywhere and survives the
// buffer swap that filtering performs.
func TestViewState_ColumnTypeSurvivesFiltering(t *testing.T) {
	b, err := createNewBufferWithData([][]string{
		{"Name", "Age"},
		{"Alice", "30"},
		{"Bob", "25"},
		{"Carol", "35"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	b.rowFreeze = 1
	b.detectAllColumnTypes()

	v := NewViewState(b)

	rows, kept, _ := v.ApplyFilter(0, FilterOptions{Query: "a", Operator: opContains})
	if !kept || rows == 0 {
		t.Fatalf("filter kept %d rows (kept=%v), expected some", rows, kept)
	}

	want, _ := v.CycleColType(1)
	if got := v.ColType(1); got != want {
		t.Errorf("ColType(1) = %v straight after cycling, want %v", got, want)
	}

	v.ClearFilter(0)
	if got := v.ColType(1); got != want {
		t.Errorf("ColType(1) = %v after clearing filters, want %v: "+
			"the type was set on the filtered copy only", got, want)
	}
}

// A filter matching nothing must not blank the view.
func TestViewState_FilterMatchingNothingIsDiscarded(t *testing.T) {
	b, err := createNewBufferWithData([][]string{
		{"Name"}, {"Alice"}, {"Bob"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	b.rowFreeze = 1

	v := NewViewState(b)
	rows, kept, _ := v.ApplyFilter(0, FilterOptions{Query: "zzz", Operator: opContains})
	if kept {
		t.Error("a filter matching nothing should not be kept")
	}
	if rows != 0 {
		t.Errorf("rows = %d, want 0", rows)
	}
	if v.Filtered() {
		t.Error("the view should report no active filter")
	}
	if v.DataRows() != 2 {
		t.Errorf("DataRows() = %d, want 2: the previous view should stand", v.DataRows())
	}
}

// Search coordinates index the visible buffer, so they have to be recomputed
// when filtering swaps it; otherwise the highlight lands on unrelated cells.
func TestViewState_SearchIsRecomputedWhenFiltersChange(t *testing.T) {
	b, err := createNewBufferWithData([][]string{
		{"Name"}, {"Alice"}, {"Bob"}, {"Anna"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	b.rowFreeze = 1

	v := NewViewState(b)
	if found, _ := v.Search(MatchSpec{Query: "a"}); found == 0 {
		t.Fatal("expected matches for \"a\"")
	}

	if _, kept, _ := v.ApplyFilter(0, FilterOptions{Query: "Anna", Operator: opEquals}); !kept {
		t.Fatal("expected the Anna filter to be kept")
	}

	// The header has one, and so has the only row left.
	if got, want := allMatches(v), []SearchResult{{0, 0}, {1, 0}}; !reflect.DeepEqual(got, want) {
		t.Errorf("matches = %v, want %v", got, want)
	}
}

// createNewBufferWithData assigned the package-level buffer instead of a local,
// so every test fixture clobbered shared state.
func TestCreateNewBufferWithData_ReturnsIndependentBuffers(t *testing.T) {
	first, err := createNewBufferWithData([][]string{{"a"}, {"1"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := createNewBufferWithData([][]string{{"b"}, {"2"}}, false)
	if err != nil {
		t.Fatal(err)
	}

	if first == second {
		t.Fatal("both fixtures are the same buffer")
	}
	if first.cont[0][0] != "a" {
		t.Errorf("first fixture holds %q, want \"a\": it was overwritten", first.cont[0][0])
	}
}

// ============================================================
// Candidate 03: one matcher behind search and filter
// ============================================================

// Search folded case with a hand-rolled lowercaser that mapped only A-Z, while
// filter used strings.ToLower, so the two disagreed on non-ASCII text.
func TestSearchAndFilterFoldCaseIdentically(t *testing.T) {
	v := viewOf(t, []string{"City"}, []string{"ÉCOLE"})
	if found, _ := v.Search(MatchSpec{Query: "école"}); found != 1 {
		t.Errorf("case-insensitive search matched %d cells, want 1", found)
	}
	if rows, _, _ := v.ApplyFilter(0, FilterOptions{Query: "école", Operator: opContains}); rows != 1 {
		t.Errorf("case-insensitive filter kept %d rows, want 1", rows)
	}
}

// The filter had no case-insensitive regex path at all: the pattern was always
// matched against the raw cell, whatever the checkbox said.
func TestFilterRegexHonoursCaseSensitivity(t *testing.T) {
	for caseSensitive, want := range map[bool]int{false: 1, true: 0} {
		v := viewOf(t, []string{"Status"}, []string{"Active"}, []string{"inactive"})
		rows, _, err := v.ApplyFilter(0, FilterOptions{Query: "^active$", Operator: opRegex, CaseSensitive: caseSensitive})
		if rows != want || err != nil {
			t.Errorf("case-sensitive %v: kept %d rows, want %d (%v)", caseSensitive, rows, want, err)
		}
	}
}

// An unusable pattern is reported, not silently treated as "matches nothing".
func TestCompileMatcher_ReportsBadRegex(t *testing.T) {
	if _, err := CompileMatcher(MatchSpec{Query: "[invalid(", Operator: opRegex}, colTypeStr); err == nil {
		t.Error("expected an error for an invalid pattern")
	}
}

// A comparison on a date column used the numeric parser, which reads every
// date as 0, so every row compared equal. The matcher now uses the column
// type's own parser.
func TestMatcher_ComparesDatesOnDateColumns(t *testing.T) {
	v := viewOf(t, []string{"Event", "When"}, []string{"Early", "2024-01-15"}, []string{"Late", "2024-12-31"})
	if got := v.ColType(1); got != colTypeDate {
		t.Fatalf("column 1 detected as %v, want Date", type2name(got))
	}
	applyFilter(t, v, 1, FilterOptions{Query: "2024-06-01", Operator: opGT})
	if got := v.ColumnValues(0); !reflect.DeepEqual(got, []string{"Late"}) {
		t.Errorf("surviving rows = %v, want Late", got)
	}
}

// A cell carrying no value must not satisfy a comparison. The old code parsed
// it to 0, so "NA" counted as less than any positive threshold.
func TestMatcher_MissingValuesFailComparisons(t *testing.T) {
	m, err := CompileMatcher(MatchSpec{Query: "10", Operator: opLT}, colTypeFloat)
	if err != nil {
		t.Fatal(err)
	}
	for _, cell := range []string{"", "NA", "N/A", "NaN", "null", "nan", "NULL", " ", "banana"} {
		if m.MatchCell(cell) {
			t.Errorf("MatchCell(%q) = true for a < comparison, want false", cell)
		}
	}
	if !m.MatchCell("5") {
		t.Error(`MatchCell("5") = false for "< 10", want true`)
	}
}

// ============================================================
// Candidate 04: detection and ordering share one parser
// ============================================================

// "1,2,3" is not a valid thousands grouping. Detection used a byte scanner
// that accepted stray commas while ordering stripped them, so the value was
// detected as numeric and then ordered as 123.
func TestNumericDetectionAgreesWithOrdering(t *testing.T) {
	if isNumericValue("1,2,3") {
		t.Error(`isNumericValue("1,2,3") = true, want false`)
	}
	if v := parseNumericValueFast("1,2,3"); v != 0 {
		t.Errorf(`parseNumericValueFast("1,2,3") = %v, want 0`, v)
	}

	// Valid groupings and digit separators still parse.
	for _, tc := range []struct {
		in   string
		want float64
	}{
		{"1,234.56", 1234.56},
		{"1_234_567", 1234567},
		{"12,345", 12345},
		{"-1,234", -1234},
	} {
		if !isNumericValue(tc.in) {
			t.Errorf("isNumericValue(%q) = false, want true", tc.in)
		}
		if got := parseNumericValueFast(tc.in); got != tc.want {
			t.Errorf("parseNumericValueFast(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// Every layout in the table must be both detectable and orderable. The two
// halves each carried their own copy of the list, and the detection guard
// rejected a layout the list contained.
func TestEveryDateLayoutIsBothDetectedAndOrdered(t *testing.T) {
	stamp := time.Date(2026, 3, 4, 15, 30, 0, 0, time.UTC)

	for _, format := range dateFormats {
		sample := stamp.Format(format)
		if !isDateValue(sample) {
			t.Errorf("isDateValue(%q) = false for layout %q", sample, format)
		}
		if parseDateValueFast(sample) == 0 {
			t.Errorf("parseDateValueFast(%q) = 0 for layout %q", sample, format)
		}
	}
}

// Sorting asks the column's type for the comparison, so callers no longer
// switch on type themselves.
func TestSortBy_UsesTheColumnsOwnOrdering(t *testing.T) {
	data := [][]string{{"n"}, {"10"}, {"9"}, {"100"}}

	lexical, err := createNewBufferWithData(data, false)
	if err != nil {
		t.Fatal(err)
	}
	lexical.rowFreeze = 1
	lexical.SortBy(0, false)
	if got := lexical.cont[1][0]; got != "10" {
		t.Errorf("string column sorted to %q first, want \"10\"", got)
	}

	numeric, err := createNewBufferWithData(data, false)
	if err != nil {
		t.Fatal(err)
	}
	numeric.rowFreeze = 1
	numeric.setColType(0, colTypeFloat)
	numeric.SortBy(0, false)
	if got := numeric.cont[1][0]; got != "9" {
		t.Errorf("numeric column sorted to %q first, want \"9\"", got)
	}
}

// ============================================================
// Candidate 05: the buffer owns its concurrency invariant
// ============================================================

// setColType and getColType took no lock, and detectAllColumnTypes ran in a
// bare goroutine while the UI read types on every cursor move. Run under
// -race, this fails if any of those paths is unguarded.
func TestBuffer_ColumnTypesAreSafeDuringLoad(t *testing.T) {
	b := createNewBuffer()
	b.rowFreeze = 1

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 400; i++ {
			_ = b.contAppendSli([]string{I2S(i), "2024-01-15", "text"}, false)
		}
	}()

	for i := 0; i < 400; i++ {
		b.detectAllColumnTypes()
		_ = b.getColType(i % 3)
		b.setColType(i%3, colTypeStr)
		b.SortBy(0, i%2 == 0)
	}
	<-done
}

// A later, wider row grew colLen without growing the type slice, so a column
// index valid for the table was out of range for its types.
func TestBuffer_ColumnTypeSliceTracksWidth(t *testing.T) {
	b := createNewBuffer()
	if err := b.contAppendSli([]string{"a", "b"}, false); err != nil {
		t.Fatal(err)
	}
	if err := b.contAppendSli([]string{"a", "b", "c", "d"}, false); err != nil {
		t.Fatal(err)
	}

	if b.colLen != 4 {
		t.Fatalf("colLen = %d, want 4", b.colLen)
	}
	if len(b.colType) < b.colLen {
		t.Errorf("len(colType) = %d, want at least colLen %d", len(b.colType), b.colLen)
	}

	// These must not panic for any column the table now has.
	for i := 0; i < b.colLen; i++ {
		b.setColType(i, colTypeFloat)
		if got := b.getColType(i); got != colTypeFloat {
			t.Errorf("getColType(%d) = %v, want Num", i, type2name(got))
		}
	}
}

// Reading a ragged file must not panic: rows short of the full width are padded
// and every accessor bounds-checks.
func TestBuffer_HandlesRaggedRows(t *testing.T) {
	b := createNewBuffer()
	if err := loadFileInto("../../data/test/inconsistent_columns.csv", b); err != nil {
		t.Skipf("fixture unavailable: %v", err)
	}
	b.detectAllColumnTypes()

	for c := 0; c < b.colLen; c++ {
		_ = tableColumn(b, c)
		_ = b.getColType(c)
		b.SortBy(c, false)
	}
}

// ============================================================
// Loading progress readout
// ============================================================

func TestFormatCount(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"0", "0"}, {"7", "7"}, {"999", "999"},
		{"1000", "1,000"}, {"12345", "12,345"},
		{"100000", "100,000"}, {"1234567", "1,234,567"},
	} {
		n, _ := strconv.Atoi(tc.in)
		if got := formatCount(n); got != tc.want {
			t.Errorf("formatCount(%s) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestProgressBar(t *testing.T) {
	const w = 10

	for _, tc := range []struct {
		percent float64
		filled  int
	}{
		{0, 0}, {5, 1}, {10, 1}, {50, 5}, {99, 9}, {100, 10},
		{-20, 0},  // clamped low
		{150, 10}, // clamped high
	} {
		got := progressBar(tc.percent, w)
		if n := len([]rune(got)); n != w {
			t.Errorf("progressBar(%v, %d) has %d cells, want %d", tc.percent, w, n, w)
		}
		filled := strings.Count(got, "█")
		if filled != tc.filled {
			t.Errorf("progressBar(%v, %d) filled %d cells, want %d (%q)",
				tc.percent, w, filled, tc.filled, got)
		}
	}

	if progressBar(50, 0) != "" {
		t.Error("a zero-width bar should render as empty")
	}
}

// Any progress at all must show a sliver, so the bar never looks stalled while
// rows are arriving.
func TestProgressBar_ShowsSliverForTinyProgress(t *testing.T) {
	if got := progressBar(0.01, 20); strings.Count(got, "█") != 1 {
		t.Errorf("progressBar(0.01, 20) = %q, want exactly one filled cell", got)
	}
	if got := progressBar(0, 20); strings.Count(got, "█") != 0 {
		t.Errorf("progressBar(0, 20) = %q, want no filled cells", got)
	}
}

// trickleReader delivers its chunks one Read at a time, pausing between them,
// standing in for a slow producer on the other end of a pipe.
type trickleReader struct {
	chunks []string
	i      int
	pause  time.Duration
}

func (r *trickleReader) Read(p []byte) (int, error) {
	if r.i >= len(r.chunks) {
		return 0, io.EOF
	}
	if r.i > 0 {
		time.Sleep(r.pause)
	}
	n := copy(p, r.chunks[r.i])
	r.i++
	return n, nil
}

// A batch used to be flushed only once full or at EOF, so a slow stream showed
// nothing beyond the separator-detection head until its producer closed. Rows
// must reach the buffer, and progress must be reported, while data is still
// arriving.
func TestIntake_FlushesPartialBatchesWhileStreaming(t *testing.T) {
	chunks := []string{"a,b,c\n"}
	for i := 0; i < intakeDetectLines; i++ {
		chunks[0] += I2S(i) + ",x,y\n"
	}
	for i := 0; i < 40; i++ {
		chunks = append(chunks, I2S(100+i)+",x,y\n")
	}

	b := createNewBuffer()
	b.rowFreeze = 1

	var mu sync.Mutex
	reports := 0
	in := Intake{
		Source:     Source{Reader: &trickleReader{chunks: chunks, pause: 15 * time.Millisecond}},
		Config:     IntakeConfig{Sep: ','},
		OnProgress: func(int, int64, int64) { mu.Lock(); reports++; mu.Unlock() },
	}

	done := make(chan error, 1)
	go func() { done <- in.Into(b) }()

	// Well before the stream ends (40 chunks x 15ms = 600ms), rows past the
	// head batch must already be visible.
	time.Sleep(300 * time.Millisecond)

	b.mu.RLock()
	midLoad := b.rowLen
	b.mu.RUnlock()
	mu.Lock()
	midReports := reports
	mu.Unlock()

	if midLoad <= intakeDetectLines+1 {
		t.Errorf("only %d rows landed mid-stream; the batch is not being flushed until EOF", midLoad)
	}
	if midReports < 2 {
		t.Errorf("only %d progress reports mid-stream, want several", midReports)
	}

	if err := <-done; err != nil {
		t.Fatal(err)
	}
	b.mu.RLock()
	total := b.rowLen
	b.mu.RUnlock()
	if total != 1+intakeDetectLines+40 {
		t.Errorf("loaded %d rows in total, want %d", total, 1+intakeDetectLines+40)
	}
}

// ============================================================
// Issue #25: separator detection and -s both failed
// ============================================================

// Supplying -s made the loader skip the block that reads the first lines, so
// no rows had been appended when it signalled the UI, and the emptiness check
// fired immediately: every forced separator reported "File is empty".
func TestIssue25_ForcedSeparatorLoadsRows(t *testing.T) {
	for _, tc := range []struct {
		name string
		sep  rune
		data string
	}{
		{"semicolon", ';', "name;age;city\nAlice;30;Berlin\nBob;25;Paris\n"},
		{"tab", '\t', "name\tage\tcity\nAlice\t30\tBerlin\nBob\t25\tParis\n"},
		{"pipe", '|', "name|age|city\nAlice|30|Berlin\nBob|25|Paris\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := createNewBuffer()
			b.rowFreeze = 1

			reportedRows := -1
			in := Intake{
				Source:     pipeSource(strings.NewReader(tc.data)),
				Config:     IntakeConfig{Sep: tc.sep},
				OnProgress: func(rows int, _, _ int64) { reportedRows = rows },
			}
			if err := in.Into(b); err != nil {
				t.Fatal(err)
			}

			if b.rowLen != 3 {
				t.Errorf("loaded %d rows, want 3", b.rowLen)
			}
			if b.colLen != 3 {
				t.Errorf("found %d columns, want 3", b.colLen)
			}
			// The first report must already carry rows, or the caller's
			// emptiness check sees an empty buffer and gives up.
			if reportedRows <= 0 {
				t.Errorf("first progress report carried %d rows, want more than 0", reportedRows)
			}
		})
	}
}

// Detection required every sampled line to hold an identical number of
// separators, so one irregular line rejected the separator and the file could
// not be opened at all.
func TestIssue25_DetectionToleratesIrregularLines(t *testing.T) {
	sd := sepDetecor{}

	for _, tc := range []struct {
		name  string
		lines []string
		want  rune
	}{
		{
			// A separator inside a quoted field is data, not structure.
			"separator inside a quoted field",
			[]string{`name;note;age`, `Alice;"has;semi";30`, `Bob;plain;25`, `Carol;"a;b;c";35`},
			';',
		},
		{
			// A column pasted in by hand leaves one row wider than the rest.
			"a ragged row",
			[]string{"a\tb\tc", "1\t2\t3", "4\t5\t6\t7", "8\t9"},
			'\t',
		},
		{
			"a blank line in the sample",
			[]string{"id;name", "1;Alice", "", "2;Bob", "3;Carol"},
			';',
		},
		{
			// The real separator is absent from the first line entirely.
			"a leading comment line",
			[]string{"# exported from a tool", "name;age;city", "Alice;30;Berlin", "Bob;25;Paris"},
			';',
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sd.sepDetect(tc.lines); got != tc.want {
				t.Errorf("sepDetect() = %q, want %q", got, tc.want)
			}
		})
	}
}

// Tolerance must not turn into guessing: a single column still has no
// separator, and one stray character in one line is not structure.
func TestIssue25_DetectionStillRefusesNonTabular(t *testing.T) {
	sd := sepDetecor{}

	for _, tc := range []struct {
		name  string
		lines []string
	}{
		{"a single alphanumeric run", []string{"justoneword", "anotherword", "thirdword"}},
		{"no lines at all", nil},
		{"only blank lines", []string{"", "   ", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sd.sepDetect(tc.lines); got != 0 {
				t.Errorf("sepDetect() = %q, want no separator", got)
			}
		})
	}
}

// A consistent separator should win over one that only appears sporadically,
// even when the sporadic one ranks higher by preference.
func TestIssue25_ConsistencyBeatsPreference(t *testing.T) {
	sd := sepDetecor{}

	lines := []string{
		"name;note;age",
		"Alice;hello, world;30",
		"Bob;plain;25",
		"Carol;a, b, c;35",
	}
	if got := sd.sepDetect(lines); got != ';' {
		t.Errorf("sepDetect() = %q, want ';' — the comma appears only in some lines", got)
	}
}

func TestIntake_RaggedRowsStayRectangular(t *testing.T) {
	input := "a,b\n" + strings.Repeat("x\n", 100) + "y,z,w\n"
	b := createNewBuffer()
	if err := (Intake{
		Source: pipeSource(strings.NewReader(input)),
		Config: IntakeConfig{Sep: ','},
	}).Into(b); err != nil {
		t.Fatal(err)
	}

	if b.rowLen != 102 || b.colLen != 3 {
		t.Fatalf("dimensions = %dx%d, want 102x3", b.rowLen, b.colLen)
	}
	for i, row := range b.cont {
		want := []string{"x", "NaN", "NaN"}
		switch i {
		case 0:
			want = []string{"a", "b", "NaN"}
		case 101:
			want = []string{"y", "z", "w"}
		}
		if !reflect.DeepEqual(row, want) {
			t.Fatalf("row %d = %v, want %v", i, row, want)
		}
	}
}

func TestBuffer_PaddingDoesNotOverwriteSharedRows(t *testing.T) {
	b := createNewBuffer()
	if err := b.contAppendSli([]string{"a", "b"}, false); err != nil {
		t.Fatal(err)
	}
	shared := []string{"x", "y", "z"}
	if err := b.contAppendSli(shared[:1], false); err != nil {
		t.Fatal(err)
	}
	if err := b.contAppendSli(shared[1:], false); err != nil {
		t.Fatal(err)
	}
	b.resizeCol(3)
	b.resizeCol(1)

	want := [][]string{{"a", "b", "NaN"}, {"x", "NaN", "NaN"}, {"y", "z", "NaN"}}
	if !reflect.DeepEqual(b.cont, want) {
		t.Fatalf("rows = %v, want %v", b.cont, want)
	}
	if !reflect.DeepEqual(shared, []string{"x", "y", "z"}) {
		t.Fatalf("shared source overwritten: %v", shared)
	}
	if b.colLen != 3 {
		t.Fatalf("column count = %d, want 3 after smaller resize", b.colLen)
	}
}

func TestBuffer_StrictRaggedRowsLeaveBufferUnchanged(t *testing.T) {
	b := createNewBuffer()
	if err := b.contAppendSli([]string{"a", "b"}, true); err != nil {
		t.Fatal(err)
	}
	for _, row := range [][]string{{"x"}, {"x", "y", "z"}, {}} {
		if err := b.contAppendSli(row, true); err == nil {
			t.Fatalf("strict append accepted %v", row)
		}
		if b.rowLen != 1 || b.colLen != 2 || !reflect.DeepEqual(b.cont, [][]string{{"a", "b"}}) {
			t.Fatalf("strict rejection changed buffer: dimensions %dx%d rows %v", b.rowLen, b.colLen, b.cont)
		}
	}
}

func TestFileDataCannotSetTerminalHyperlinks(t *testing.T) {
	for _, payload := range []string{
		"[:::\a\x1b[2J]X",
		"[:::https://example.com/[a]]X",
		"[:::bad\u009c\u009b2J]X",
	} {
		for _, boundary := range []string{"cells", "footer", "stats"} {
			t.Run(boundary+"/"+payload, func(t *testing.T) {
				initView()
				args.setDefault()
				input := payload + ",value\n" + payload + ",ok\n"
				b := view.BeginLoad()
				if err := (Intake{Source: pipeSource(strings.NewReader(input)), Config: IntakeConfig{Sep: ','}}).Into(b); err != nil {
					t.Fatal(err)
				}
				if err := drawUI(); err != nil {
					t.Fatal(err)
				}
				var primitive tview.Primitive = bufferTable
				switch boundary {
				case "footer":
					applyFilter(t, view, 0, FilterOptions{Query: payload, Operator: opContains})
					args.FileName = payload
					foot.say("%s", payload)
					_, primitive = UI.GetFrontPage()
				case "stats":
					showStatsDialog(summarise([]string{payload}, colTypeStr), payload, colTypeStr)
					primitive = UI
				}
				screen := tcell.NewSimulationScreen("UTF-8")
				if err := screen.Init(); err != nil {
					t.Fatal(err)
				}
				defer screen.Fini()
				screen.SetSize(240, 60)
				primitive.SetRect(0, 0, 240, 60)
				primitive.Draw(screen)
				for y := 0; y < 60; y++ {
					for x := 0; x < 240; x++ {
						_, _, style, _ := screen.GetContent(x, y)
						if style != style.Url("") {
							t.Fatalf("file data set hyperlink style %#v at %d,%d", style, x, y)
						}
					}
				}
			})
		}
	}
}

func TestFatalErrorQuotesTerminalControls(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = reader.Close()
		_ = writer.Close()
	}()
	oldStdout, oldDebug := os.Stdout, debug
	os.Stdout, debug = writer, true
	defer func() { os.Stdout, debug = oldStdout, oldDebug }()
	const message = "bad input\a\x1b[2J\u009b"
	fatalError(errors.New(message))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(output), strconv.Quote(message)) {
		t.Fatalf("diagnostic did not quote control bytes: %q", output)
	}
}

func TestTableShowsMarkupAsLiteralData(t *testing.T) {
	for _, text := range []string{"[red]X", "[[red]X", "[a[]X", "[", "[:::https://example.com/[a]]X", "[é]"} {
		t.Run(text, func(t *testing.T) {
			initView()
			args.setDefault()
			b, err := createNewBufferWithData([][]string{{"header"}, {text}}, true)
			if err != nil {
				t.Fatal(err)
			}
			view = NewViewState(b)
			screen := tcell.NewSimulationScreen("UTF-8")
			if err := screen.Init(); err != nil {
				t.Fatal(err)
			}
			defer screen.Fini()
			screen.SetSize(100, 1)
			cell := (bufferContent{}).GetCell(1, 0)
			tview.Print(screen, cell.Text, 0, 0, 100, tview.AlignLeft, tcell.ColorWhite)
			var rendered strings.Builder
			for x := 0; x < 100; x++ {
				r, combining, _, _ := screen.GetContent(x, 0)
				if r != 0 {
					rendered.WriteRune(r)
					rendered.WriteString(string(combining))
				}
			}
			if got := strings.TrimSpace(rendered.String()); got != text {
				t.Fatalf("rendered %q, want literal %q", got, text)
			}
		})
	}
}

func TestRowViewerShowsFullValuesAndSelectedField(t *testing.T) {
	initView()
	args.setDefault()
	value := strings.Repeat("long paragraph ", 100) + "complete value\nsecond line"
	buf, err := createNewBufferWithData([][]string{{"First", "Notes"}, {strings.Repeat("preceding field ", 80), value}}, true)
	if err != nil {
		t.Fatal(err)
	}
	view = NewViewState(buf)
	if err := drawUI(); err != nil {
		t.Fatal(err)
	}
	bufferTable.Select(1, 1)
	bufferTable.InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
	reader, ok := app.GetFocus().(*tview.TextView)
	if !ok || UI.GetPage("rowViewer") != reader {
		t.Fatal("Enter did not focus the row viewer")
	}
	if !strings.Contains(reader.GetText(true), value) {
		t.Fatal("row viewer truncated or changed the complete value")
	}
	if got := reader.GetHighlights(); !reflect.DeepEqual(got, []string{"field-1"}) {
		t.Fatalf("highlight = %v, want selected field", got)
	}
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(40, 10)
	UI.SetRect(0, 0, 40, 10)
	UI.Draw(screen)
	if row, _ := reader.GetScrollOffset(); row == 0 {
		t.Fatal("row viewer did not scroll past the long preceding field")
	}
	reader.InputHandler()(tcell.NewEventKey(tcell.KeyPgDn, 0, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
	UI.Draw(screen)
	if row, _ := reader.GetScrollOffset(); row == 0 {
		t.Fatal("Page Down did not scroll the wrapped value")
	}
	reader.InputHandler()(tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
	if row, col := bufferTable.GetSelection(); row != 1 || col != 1 || app.GetFocus() != bufferTable || !userMovedCursor {
		t.Fatalf("viewer did not restore the selected cell: %d,%d", row, col)
	}
}

func TestRowViewerNavigatesFilteredAndSortedRecords(t *testing.T) {
	initView()
	args.setDefault()
	buf, err := createNewBufferWithData([][]string{{"Name", "Status"}, {"Charlie", "keep"}, {"Hidden", "drop"}, {"Alice", "keep"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	view = NewViewState(buf)
	applyFilter(t, view, 1, FilterOptions{Query: "keep", Operator: opEquals})
	view.SortBy(0, false)
	if err := drawUI(); err != nil {
		t.Fatal(err)
	}
	bufferTable.Select(0, 0)
	bufferTable.InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
	reader := app.GetFocus().(*tview.TextView)
	if !strings.Contains(reader.GetText(true), "Alice") || strings.Contains(reader.GetText(true), "Hidden") {
		t.Fatal("header selection did not open the first filtered and sorted record")
	}
	for _, key := range []rune{'p', 'n', 'n'} {
		reader.InputHandler()(tcell.NewEventKey(tcell.KeyRune, key, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
	}
	if !strings.Contains(reader.GetText(true), "Charlie") || !strings.Contains(reader.GetTitle(), "2/2") {
		t.Fatal("next record navigation did not stop at the final visible record")
	}
	reader.InputHandler()(tcell.NewEventKey(tcell.KeyRune, 'q', tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
	if row, _ := bufferTable.GetSelection(); row != 2 {
		t.Fatalf("closed on row %d, want the inspected row 2", row)
	}
}

func TestRowViewerHandlesHeaderlessAndEmptyData(t *testing.T) {
	for _, header := range []bool{true, false} {
		initView()
		args.setDefault()
		buf, err := createNewBufferWithData([][]string{{"first"}}, true)
		if err != nil {
			t.Fatal(err)
		}
		view = NewViewState(buf)
		if !header {
			applyFreezeMode(buf, -1)
		}
		if err := drawUI(); err != nil {
			t.Fatal(err)
		}
		showRowViewer(0, 0)
		reader, ok := app.GetFocus().(*tview.TextView)
		if header && UI.GetPage("rowViewer") != nil {
			t.Fatal("header-only input opened a row viewer")
		}
		if !header && (!ok || !strings.Contains(reader.GetText(true), "Column 1\nfirst")) {
			t.Fatal("headerless input lost the first row or column label")
		}
	}
	initView()
	args.setDefault()
	if err := drawUI(); err != nil {
		t.Fatal(err)
	}
	showRowViewer(0, 0)
	if UI.GetPage("rowViewer") != nil {
		t.Fatal("empty data opened a row viewer")
	}
}

func TestRowViewerTreatsMarkupAsLiteralData(t *testing.T) {
	initView()
	args.setDefault()
	const payload = "[:::\a\x1b[2J]X"
	buf, err := createNewBufferWithData([][]string{{payload}, {payload + "[red]literal"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	view = NewViewState(buf)
	if err := drawUI(); err != nil {
		t.Fatal(err)
	}
	showRowViewer(1, 0)
	reader := app.GetFocus().(*tview.TextView)
	if got := reader.GetText(true); !strings.Contains(got, `[:::\a\x1b[2J]X[red]literal`) {
		t.Fatalf("file data was interpreted as markup: %q", got)
	}
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(80, 15)
	UI.SetRect(0, 0, 80, 15)
	UI.Draw(screen)
	for y := 0; y < 15; y++ {
		for x := 0; x < 80; x++ {
			_, _, style, _ := screen.GetContent(x, y)
			if style != style.Url("") {
				t.Fatalf("file data set a hyperlink at %d,%d", x, y)
			}
		}
	}
}

func TestRowViewerShowsControlBytesWithoutChangingStoredValues(t *testing.T) {
	initView()
	args.setDefault()
	const name = "Name\x00\x1b"
	const value = "first\a\b\f\r\v\x00\x1b\u0085\u009b\nsecond\tfield"
	buf, err := createNewBufferWithData([][]string{{name}, {value}}, true)
	if err != nil {
		t.Fatal(err)
	}
	view = NewViewState(buf)
	if err := drawUI(); err != nil {
		t.Fatal(err)
	}
	showRowViewer(1, 0)
	reader := app.GetFocus().(*tview.TextView)
	want := "1 Name\\x00\\x1b\nfirst\\a\\b\\f\\r\\v\\x00\\x1b\\u0085\\u009b\nsecond\tfield\n\n"
	if got := reader.GetText(true); got != want {
		t.Fatalf("readable record = %q, want %q", got, want)
	}
	for _, r := range reader.GetText(false) {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			t.Fatalf("raw control rune %q reached the text view", r)
		}
	}
	if got, _ := view.Cell(1, 0); view.ColumnName(0) != name || got != value || buf.cont[1][0] != value {
		t.Fatal("displaying control bytes changed the original field")
	}
}

func TestColumnNameUsesOneBasedFallbackAndRejectsNegativeIndex(t *testing.T) {
	b, err := createNewBufferWithData([][]string{{"Name"}, {"Alice"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	v := NewViewState(b)
	if got := v.ColumnName(-1); got != "" {
		t.Fatalf("negative column name = %q, want empty", got)
	}
	applyFreezeMode(b, -1)
	if got := v.ColumnName(0); got != "Column 1" {
		t.Fatalf("headerless column name = %q, want Column 1", got)
	}
}

func TestRowViewerUsesExistingPalette(t *testing.T) {
	initView()
	args.setDefault()
	buf, err := createNewBufferWithData([][]string{{"Field", "Other"}, {"value", "text"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	view = NewViewState(buf)
	if err := drawUI(); err != nil {
		t.Fatal(err)
	}
	showRowViewer(1, 0)
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(80, 20)
	UI.SetRect(0, 0, 80, 20)
	UI.Draw(screen)
	reader := app.GetFocus().(*tview.TextView)
	for _, y := range []int{2, 4} {
		reader.MouseHandler()(tview.MouseLeftClick, tcell.NewEventMouse(2, y, tcell.Button1, 0), func(p tview.Primitive) { app.SetFocus(p) })
	}
	if got := reader.GetHighlights(); !reflect.DeepEqual(got, []string{"field-0"}) {
		t.Fatalf("mouse click changed the grid-selected field: %v", got)
	}
	if consumed, _ := reader.MouseHandler()(tview.MouseScrollDown, tcell.NewEventMouse(2, 2, tcell.WheelDown, 0), func(p tview.Primitive) { app.SetFocus(p) }); !consumed {
		t.Fatal("palette styling blocked mouse scrolling")
	}
	UI.Draw(screen)
	selected, body := false, false
	for y := 1; y < 19; y++ {
		for x := 0; x < 80; x++ {
			r, _, style, _ := screen.GetContent(x, y)
			fg, bg, attrs := style.Decompose()
			if r == 'F' {
				selected = true
				if fg != tcell.ColorWhite || bg != tcell.NewRGBColor(80, 120, 160) || attrs&tcell.AttrBold == 0 {
					t.Fatalf("selected field style = %#v, want table selection colors", style)
				}
			}
			if r == 'v' {
				body = true
				if fg != cellTextColor || bg != backdropColor {
					t.Fatalf("value style = %#v, want table text on dialog background", style)
				}
			}
		}
	}
	if !selected || !body {
		t.Fatal("selected label or value was not rendered")
	}
	_, _, border, _ := screen.GetContent(0, 0)
	if fg, _, _ := border.Decompose(); fg != footerCentreColor {
		t.Fatal("row viewer border did not use the existing blue accent")
	}
}

func TestColumnVisibilityRetainsInputAndSourceIndices(t *testing.T) {
	initView()
	args.setDefault()
	args.HideNum = []int{2}
	input := "id,secret,score\n1,hidden token,20\n2,other,10\n"
	if err := (Intake{Source: pipeSource(strings.NewReader(input)), Config: args.intakeConfig()}).Into(view.BeginLoad()); err != nil {
		t.Fatal(err)
	}
	if err := drawUI(); err != nil {
		t.Fatal(err)
	}
	if count := len(view.FileColumns()); count != 3 || view.HiddenColumns() != 1 || bufferTable.GetColumnCount() != 2 {
		t.Fatalf("%d file columns, %d hidden, %d shown", count, view.HiddenColumns(), bufferTable.GetColumnCount())
	}
	if got := shownFileColumns(view); !reflect.DeepEqual(got, []int{0, 2}) {
		t.Fatalf("visible source columns = %v", got)
	}
	if got := strings.TrimSpace((bufferContent{}).GetCell(1, 1).Text); got != "20" {
		t.Fatalf("second displayed value = %q", got)
	}
	if found, _ := view.Search(MatchSpec{Query: "hidden token"}); found != 0 {
		t.Fatalf("search returned %d matches in hidden column", found)
	}
	view.ClearSearch()
	bufferTable.Select(1, 1)
	bufferTable.InputHandler()(tcell.NewEventKey(tcell.KeyRune, 's', 0), func(p tview.Primitive) { app.SetFocus(p) })
	if got, _ := view.Cell(1, 1); got != "10" {
		t.Fatalf("sort used the wrong column, first score = %q", got)
	}
	bufferTable.InputHandler()(tcell.NewEventKey(tcell.KeyRune, 'W', 0), func(p tview.Primitive) { app.SetFocus(p) })
	if err := view.SetColumnVisibility([]bool{true, true, true}); err != nil {
		t.Fatal(err)
	}
	if _, ok := view.ColumnWidth(2); !ok {
		t.Fatal("the width limit did not stay with its column")
	}
	if _, ok, _ := view.ApplyFilter(1, FilterOptions{Query: "hidden token", Operator: opEquals}); !ok {
		t.Fatal("the restored column could not be filtered")
	}
	if err := view.HideColumn(1); err != nil {
		t.Fatal(err)
	}
	if view.DataRows() != 1 || view.FilterCount() != 1 {
		t.Fatal("hiding a column dropped its filter")
	}
	if err := view.SetColumnVisibility([]bool{true, true, true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := view.Cell(1, 1); got != "hidden token" || view.FilterCount() != 1 {
		t.Fatal("restoring column lost its value or filter")
	}
}

func TestColumnPickerStagesChangesAndKeepsOneVisible(t *testing.T) {
	initView()
	args.setDefault()
	b, err := createNewBufferWithData([][]string{{"id", "name"}, {"1", "Alice"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	view = NewViewState(b)
	if err := drawUI(); err != nil {
		t.Fatal(err)
	}
	send := func(key tcell.Key, r rune) {
		app.GetFocus().InputHandler()(tcell.NewEventKey(key, r, 0), func(p tview.Primitive) { app.SetFocus(p) })
	}
	app.SetFocus(bufferTable)
	send(tcell.KeyRune, 'c')
	send(tcell.KeyRune, ' ')
	if visibleCols() != 2 {
		t.Fatal("picker changed visibility before apply")
	}
	send(tcell.KeyEscape, 0)
	if visibleCols() != 2 || app.GetFocus() != bufferTable {
		t.Fatal("cancel changed view or lost focus")
	}
	send(tcell.KeyRune, 'c')
	send(tcell.KeyRune, ' ')
	send(tcell.KeyRune, 'q')
	if UI.GetPage("columnPicker") != nil || visibleCols() != 2 || app.GetFocus() != bufferTable {
		t.Fatal("q did not cancel the picker and discard staged changes")
	}
	send(tcell.KeyRune, 'c')
	send(tcell.KeyRune, ' ')
	send(tcell.KeyEnter, 0)
	if !reflect.DeepEqual(shownFileColumns(view), []int{1}) || app.GetFocus() != bufferTable {
		t.Fatalf("apply failed: visible %v", shownFileColumns(view))
	}
	send(tcell.KeyRune, 'x')
	if !reflect.DeepEqual(shownFileColumns(view), []int{1}) {
		t.Fatal("last column was hidden")
	}
	send(tcell.KeyRune, 'c')
	send(tcell.KeyRune, ' ')
	send(tcell.KeyEnter, 0)
	if _, ok := app.GetFocus().(*tview.List); !ok {
		t.Fatal("invalid empty selection closed picker")
	}
	send(tcell.KeyEscape, 0)
}

func TestColumnVisibilityCLIValidationAndStreamingGrowth(t *testing.T) {
	for _, test := range []struct {
		show, hide []int
		want       []int
		invalid    bool
	}{
		{nil, nil, []int{0, 1}, false},
		{[]int{2}, nil, []int{1}, false},
		{nil, []int{1}, []int{1}, false},
		{[]int{1}, []int{2}, nil, true},
		{[]int{0}, nil, nil, true},
		{nil, []int{3}, []int{0, 1}, false},
		{nil, []int{1, 2}, []int{}, false},
	} {
		b, err := createNewBufferWithData([][]string{{"a", "b"}, {"1", "2"}}, true)
		if err != nil {
			t.Fatal(err)
		}
		v := NewViewState(b)
		err = v.ConfigureColumns(test.show, test.hide)
		if (err != nil) != test.invalid {
			t.Fatalf("show=%v hide=%v: %v", test.show, test.hide, err)
		}
		if test.invalid {
			continue
		}
		if !reflect.DeepEqual(shownFileColumns(v), test.want) {
			t.Fatalf("visible = %v, want %v", shownFileColumns(v), test.want)
		}
		if err := b.contAppendSli([]string{"3", "4", "5"}, false); err != nil {
			t.Fatal(err)
		}
		v.RowsArrived()
		want := slices.Clone(test.want)
		if len(test.show) == 0 && !slices.Contains(test.hide, 3) {
			want = append(want, 2)
		}
		if !reflect.DeepEqual(shownFileColumns(v), want) {
			t.Fatalf("grown visible = %v, want %v", shownFileColumns(v), want)
		}
		snapshot := make([]bool, 2)
		for _, column := range test.want {
			snapshot[column] = true
		}
		if err := v.SetColumnVisibility(snapshot); err != nil {
			t.Fatalf("picker snapshot after growth: %v", err)
		}
		if !reflect.DeepEqual(shownFileColumns(v), want) {
			t.Fatalf("picker snapshot changed later columns: %v, want %v", shownFileColumns(v), want)
		}
	}
}

func TestColumnSelectionWaitsForWiderStreamRows(t *testing.T) {
	initView()
	args.setDefault()
	args.ShowNum = []int{3}
	args.Sep = ","
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = reader.Close(); _ = writer.Close() })
	ready := make(chan struct{})
	done := make(chan error, 1)
	var once sync.Once
	table := view.BeginLoad()
	go func() {
		done <- (Intake{Source: pipeSource(reader), Config: args.intakeConfig(), OnProgress: func(int, int64, int64) {
			once.Do(func() { close(ready) })
		}}).Into(table)
	}()
	if _, err := io.WriteString(writer, "a,b\n"+strings.Repeat("1,2\n", 9)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("initial batch did not load")
	}
	if err := drawUI(); err != nil {
		t.Fatalf("pending column rejected before EOF: %v", err)
	}
	if visibleCols() != 0 || !strings.Contains(footerSays(200), waitingForColumns) {
		t.Fatal("pending selection did not remain pending")
	}
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(80, 20)
	UI.SetRect(0, 0, 80, 20)
	UI.Draw(screen)
	if _, err := io.WriteString(writer, "3,4,late\n"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not complete")
	}
	view.EndLoad()
	if err := validateLoadedColumns(table); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(shownFileColumns(view), []int{2}) {
		t.Fatalf("late column not displayed: %v", shownFileColumns(view))
	}
	if got := strings.TrimSpace((bufferContent{}).GetCell(10, 0).Text); got != "late" {
		t.Fatalf("late value = %q", got)
	}
	args.ShowNum = []int{4}
	if err := validateLoadedColumns(table); err == nil {
		t.Fatal("missing column accepted at EOF")
	}
	args.ShowNum = nil
	args.HideNum = []int{1, 2, 3}
	if err := validateLoadedColumns(table); err == nil {
		t.Fatal("all columns hidden at EOF")
	}
}

// captureFatal returns what f prints, with fatalError kept from exiting.
func captureFatal(t *testing.T, f func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = reader.Close()
		_ = writer.Close()
	}()
	oldStdout, oldDebug := os.Stdout, debug
	os.Stdout, debug = writer, true
	defer func() { os.Stdout, debug = oldStdout, oldDebug }()
	f()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(output)
}

// closingScreen marks in the output when the terminal is handed back.
type closingScreen struct{ tcell.SimulationScreen }

func (s closingScreen) Fini() {
	fmt.Print("<screen closed>")
	s.SimulationScreen.Fini()
}

// What is printed while the viewer still has the terminal goes to its own
// screen and vanishes with it, so ftv seemed to quit for no reason.
func TestFatalErrorIsPrintedAfterTheScreenCloses(t *testing.T) {
	initView()
	app.SetScreen(closingScreen{tcell.NewSimulationScreen("UTF-8")})
	output := captureFatal(t, func() { fatalError(errors.New("the reason")) })
	closed, reason := strings.Index(output, "<screen closed>"), strings.Index(output, "the reason")
	if closed < 0 || reason < closed {
		t.Errorf("the reason was not printed after the screen closed: %q", output)
	}
}

// ============================================================
// Excel workbooks and their sheets
// ============================================================

// tview follows the end of a table that was first painted with rows to spare,
// which left a sheet showing its last rows with the cursor on its first.
func TestLoadingKeepsTheTopInViewUntilTheCursorMoves(t *testing.T) {
	release := make(chan []string)
	v := startViewer(t, &sheetSet{list: []*sheet{
		fixedSheet("First", []string{"a"}, []string{"1"}),
		slowSheet("Slow", release, io.EOF),
	}})
	v.press(tcell.KeyTab)
	release <- []string{"header"} // frozen, so always on screen
	for i := 1; i < intakeDetectLines; i++ {
		release <- []string{"early"}
	}
	v.waitFor("the first rows", func() bool { return visibleRows() == intakeDetectLines })
	v.waitFor("the footer to count them", func() bool { return strings.Contains(footerSays(200), "9×1") })
	for i := 0; i < 500; i++ {
		release <- []string{"later"}
	}
	close(release)
	v.waitLoaded("Slow")
	if text := v.text(); !strings.Contains(text, "early") {
		t.Errorf("the table scrolled away from the top:\n%s", text)
	}
}

// The strip of sheet names took the focus when clicked and answers to no keys,
// so not even q worked afterwards.
func TestSheets_ClickingTheStripLeavesTheKeyboardWorking(t *testing.T) {
	v := startViewer(t, openTestWorkbook(t, ""))
	const x, y = 60, 28
	if row := strings.Split(v.text(), "\n")[y]; !strings.Contains(row, "[Summary]") {
		t.Fatalf("the strip is not on row %d: %q", y, row)
	}
	v.screen.InjectMouse(x, y, tcell.Button1, tcell.ModNone)
	v.screen.InjectMouse(x, y, tcell.ButtonNone, tcell.ModNone)
	v.screen.InjectKey(tcell.KeyRune, 'j', tcell.ModNone)
	v.waitFor("j to move the cursor", func() bool { row, _ := bufferTable.GetSelection(); return row == 1 })
}

// Every row was filled out to the widest, so one value in Excel's last column
// took a small sheet to over a gigabyte.
func TestWorkbook_AStrayCellDoesNotWidenEveryRow(t *testing.T) {
	const rows = 2000
	for _, stray := range []int{1, rows} {
		var xml strings.Builder
		for r := 1; r <= rows; r++ {
			fmt.Fprintf(&xml, `<row r="%d"><c r="A%d"><v>%d</v></c>`, r, r, r)
			if r == stray {
				fmt.Fprintf(&xml, `<c r="XFD%d"><v>7</v></c>`, r)
			}
			xml.WriteString(`</row>`)
		}
		book, err := openWorkbook(writeWorkbook(t, map[string]string{"xl/worksheets/sheet1.xml": sheetXML(xml.String())}))
		if err != nil {
			t.Fatal(err)
		}
		src, err := book.source(0)
		if err != nil {
			t.Fatal(err)
		}

		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		b := createNewBuffer()
		if err := (Intake{Source: src}).Into(b); err != nil {
			t.Fatal(err)
		}
		runtime.GC()
		runtime.ReadMemStats(&after)
		_ = book.Close()

		if held := (int64(after.HeapAlloc) - int64(before.HeapAlloc)) >> 20; held > 20 {
			t.Errorf("stray cell in row %d: %d rows hold %d MB", stray, rows, held)
		}
		if last := tableColumn(b, maxSheetCols-1); len(last) != rows || last[stray-1] != "7" || last[rows/2] != "" {
			t.Errorf("stray cell in row %d: the last column is wrong", stray)
		}
	}
}

// A workbook row is kept as short as the file has it, so a missing cell has to
// be found as the blank it shows.
func TestWorkbook_MissingCellsMatchAsBlanks(t *testing.T) {
	b := createNewBuffer()
	rows := cellsSource([]string{"name", "note"}, []string{"a", "x"}, []string{"b"}, []string{}, []string{"c", "y"})
	if err := (Intake{Source: rows}).Into(b); err != nil {
		t.Fatal(err)
	}
	blank := MatchSpec{Query: "^$", Operator: opRegex}
	v := NewViewState(b)
	searchFor(t, v, blank)
	if got, want := allMatches(v), []SearchResult{{3, 0}, {2, 1}, {3, 1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("blank cells = %v, want %v", got, want)
	}
	applyFilter(t, v, 1, blank)
	if got := v.ColumnValues(0); !reflect.DeepEqual(got, []string{"b", ""}) {
		t.Errorf("rows with a blank note = %q", got)
	}
}

// Tags are not matched up while reading, so a closing tag with no opening one
// reached a cell in column -1, and a second one overwrote the cell before it.
func TestXlsx_StrayClosingCellTagIsAnError(t *testing.T) {
	for name, cells := range map[string]string{
		"before any cell": `<v>1</v></c>`,
		"after a cell":    `<c r="A1"><v>1</v></c><v>2</v></c>`,
	} {
		t.Run(name, func(t *testing.T) {
			fn := writeWorkbook(t, map[string]string{"xl/worksheets/sheet1.xml": sheetXML(`<row r="1">` + cells + `</row>`)})
			if rows, err := readSheet(t, fn, 0); err == nil || !strings.Contains(err.Error(), "damaged") {
				t.Errorf("rows = %q, error = %v, want one saying the file is damaged", rows, err)
			}
		})
	}
}

// startingSheet is a sheet with enough rows to come on screen, which then fails
// when release is closed.
func startingSheet() (s *sheet, release chan []string) {
	release = make(chan []string, intakeDetectLines)
	for i := 0; i < intakeDetectLines; i++ {
		release <- []string{"1"}
	}
	return slowSheet("Bad", release, errors.New("cell A99: damaged")), release
}

// A failure of the sheet ftv started on closed the program, whichever sheet was
// being read by then.
func TestSheets_FailedStartingSheetLeavesTheOthersOpen(t *testing.T) {
	bad, release := startingSheet()
	v := startViewerWhileLoading(t, &sheetSet{list: []*sheet{bad, fixedSheet("Good", []string{"a"}, []string{"1"}, []string{"2"})}})
	v.press(tcell.KeyTab)
	v.waitLoaded("Good")
	close(release)
	v.waitFor("the failed sheet to be dropped", func() bool { return bad.view == nil })
	v.press('j')
	v.on(func() {
		if row, _ := bufferTable.GetSelection(); sheets.active().name != "Good" || row != 1 {
			t.Errorf("on %q row %d, want Good row 1", sheets.active().name, row)
		}
	})

	// It is still listed, and says why when it is chosen again.
	v.press(tcell.KeyTab)
	v.waitFor("the error", func() bool { return sheets.active().name == "Good" && strings.Contains(v.painted(), "damaged") })
}

func TestSheets_FailedStartingSheetAloneEndsTheViewer(t *testing.T) {
	bad, release := startingSheet()
	output := captureFatal(t, func() {
		v := startViewerWhileLoading(t, &sheetSet{list: []*sheet{bad}})
		close(release)
		select {
		case <-v.stopped:
		case <-time.After(5 * time.Second):
			t.Error("the viewer is still running with nothing to show")
		}
	})
	if !strings.Contains(output, "damaged") {
		t.Errorf("the reason is missing: %q", output)
	}
}

// --columns can only be checked against the whole sheet, by which time the
// viewer is running.
func TestSheets_AColumnThatNeverArrivesEndsTheViewer(t *testing.T) {
	release := make(chan []string, intakeDetectLines)
	for i := 0; i < intakeDetectLines; i++ {
		release <- []string{"1"}
	}
	output := captureFatal(t, func() {
		v := startViewerWhileLoading(t, &sheetSet{list: []*sheet{slowSheet("Data", release, io.EOF)}})
		v.on(func() { args.ShowNum = []int{9} })
		close(release)
		select {
		case <-v.stopped:
		case <-time.After(5 * time.Second):
			t.Error("the viewer accepted a column that does not exist")
		}
	})
	if !strings.Contains(output, "9") {
		t.Errorf("the message does not name the column: %q", output)
	}
}

// The readout of a sheet still loading repaints the footer fifty times a
// second, so an error there was gone before it could be read.
func TestSheets_ErrorStaysUntilTheUserActs(t *testing.T) {
	release := make(chan []string)
	defer close(release)
	v := startViewer(t, &sheetSet{list: []*sheet{
		fixedSheet("First", []string{"a"}, []string{"1"}),
		slowSheet("Slow", release, io.EOF),
		{name: "Gone", open: func() (Source, error) { return Source{}, errors.New("sheet Gone: missing") }},
	}})
	v.press(tcell.KeyTab)
	loading := func() bool { return strings.Contains(v.painted(), "0 rows") }
	v.waitFor("the loading readout", loading)
	for name, act := range map[string]func(){
		"a key": func() { v.press('j') },
		"a click": func() {
			v.screen.InjectMouse(1, 1, tcell.Button1, tcell.ModNone)
			v.screen.InjectMouse(1, 1, tcell.ButtonNone, tcell.ModNone)
		},
	} {
		v.press(tcell.KeyTab)
		time.Sleep(5 * progressRefreshInterval)
		if text := v.text(); !strings.Contains(text, "missing") {
			t.Errorf("the error did not stay:\n%s", text)
		}
		act()
		v.waitFor("the loading readout to return after "+name, func() bool {
			return loading() && !strings.Contains(v.painted(), "missing")
		})
	}
}

// The footer's three texts share one line, and the file name and position were
// painted over the ends of a long error.
func TestSheets_LongErrorIsShownWhole(t *testing.T) {
	const message = "sheet Results [2024]: cell AB1204: refers to text 51873, which the workbook does not hold"
	v := startViewer(t, &sheetSet{list: []*sheet{
		fixedSheet("First", []string{"a"}, []string{"1"}),
		{name: "Gone", open: func() (Source, error) { return Source{}, errors.New(message) }},
	}})
	v.on(func() { v.screen.SetSize(80, 24) })
	v.press(tcell.KeyTab)
	if text := v.text(); !strings.Contains(strings.Join(strings.Fields(text), " "), message) {
		t.Errorf("the error is cut off:\n%s", text)
	}
}

// Lap times a few hundredths apart all showed the same.
func TestCellStyle_ShowsFractionsOfASecond(t *testing.T) {
	for _, tt := range []struct {
		name string
		id   int
		code string
		raw  string
		want string
	}{
		{"as entered", 164, "mm:ss.00", "9.6597222222222E-4", "00:01:23.46"},
		{"beyond what the format shows", 164, "mm:ss.0", "9.6592592592593E-4", "00:01:23.456"},
		{"built-in", 47, "", "9.6597222222222E-4", "00:01:23.46"},
		{"elapsed", 164, "[s].00", "9.6597222222222E-4", "00:01:23.46"},
		{"with a date", 164, "yyyy-mm-dd hh:mm:ss.000", "45582.64583912037", "2024-10-17 15:30:00.5"},
		{"whole seconds", 164, "mm:ss.00", "9.6064814814815E-4", "00:01:23"},
		{"rounds up to the next minute", 164, "mm:ss.000", "6.9443981481481E-4", "00:01:00"},
		{"not when the format leaves them out", 164, "h:mm:ss", "9.6597222222222E-4", "00:01:23"},
	} {
		if got := parseCellStyle(tt.id, tt.code).render(tt.raw, false); got != tt.want {
			t.Errorf("%s: %q = %q, want %q", tt.name, tt.code, got, tt.want)
		}
	}
}

func TestSortBy_TimesAreOrderedByTime(t *testing.T) {
	for name, tt := range map[string]struct{ in, want []string }{
		"durations of 100 hours and more": {
			[]string{"96:30:00", "160:00:00", "", "08:00:00", "174:00:00"},
			[]string{"08:00:00", "96:30:00", "160:00:00", "174:00:00", ""},
		},
		"dates within one second": {
			[]string{"2024-10-17 15:30:00.5", "2024-10-17 15:30:00.25", "2024-10-17 15:30:00"},
			[]string{"2024-10-17 15:30:00", "2024-10-17 15:30:00.25", "2024-10-17 15:30:00.5"},
		},
		"anything else in the column leaves it text": {
			[]string{"96:30:00", "160:00:00", "late"},
			[]string{"160:00:00", "96:30:00", "late"},
		},
		"minutes past 59 are not a time": {
			[]string{"9:75:00", "10:75:00"},
			[]string{"10:75:00", "9:75:00"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			rows := [][]string{{"time"}}
			for _, value := range tt.in {
				rows = append(rows, []string{value})
			}
			b, err := createNewBufferWithData(rows, true)
			if err != nil {
				t.Fatal(err)
			}
			b.detectAllColumnTypes()
			b.SortBy(0, false)
			if got := tableColumn(b, 0)[1:]; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ascending = %q\nwant        %q", got, tt.want)
			}
			b.SortBy(0, true)
			present := slices.DeleteFunc(slices.Clone(tt.want), isMissing) // what is missing stays last
			slices.Reverse(present)
			tt.want = append(present, tt.want[len(present):]...)
			if got := tableColumn(b, 0)[1:]; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("descending = %q\nwant         %q", got, tt.want)
			}
		})
	}
}

// Counting began at the first row with content, so the number of the row above
// the header, as Excel shows it, skipped the header too.
func TestWorkbook_SkipLinesCountsFromExcelsFirstRow(t *testing.T) {
	b := createNewBuffer()
	rows := cellsSource([]string{}, []string{"Report title"}, []string{}, []string{"name"}, []string{"1"})
	if err := (Intake{Source: rows, Config: IntakeConfig{SkipLines: 3}}).Into(b); err != nil {
		t.Fatal(err)
	}
	if got := tableColumn(b, 0); !reflect.DeepEqual(got, []string{"name", "1"}) {
		t.Errorf("rows = %q, want the header in row 4 first", got)
	}
}

// Formats made only of a weekday or an era year use letters of their own, and
// showed the serial number.
func TestCellStyle_EastAsianDateLetters(t *testing.T) {
	for code, want := range map[string]string{
		"[$-804]aaaa;@":       "2024-10-17",
		"aaa":                 "2024-10-17",
		"[$-411]ge":           "2024-10-17",
		`[$-411]ggge"年"`:      "2024-10-17",
		"General":             "45582",
		"+General;-General;0": "45582",
		`General" age"`:       "45582",
		"0.00E+00":            "45582",
		"#,##0 Ga":            "45582",
	} {
		if got := parseCellStyle(164, code).render("45582", false); got != want {
			t.Errorf("%s = %q, want %q", code, got, want)
		}
	}
}

// ============================================================
// The view stays correct as rows, types, filters and sorts change
// ============================================================

// numberedRows feeds a sheet named Data with rows "row0", 0 and so on. It comes
// up showing count of them, and more are sent with send.
type numberedRows struct {
	*viewerUnderTest
	release chan []string
	sent    int
}

func startNumberedRows(t *testing.T, count int) *numberedRows {
	t.Helper()
	d := &numberedRows{release: make(chan []string, 1000)}
	d.release <- []string{"name", "n"}
	go d.send(count)
	d.viewerUnderTest = startViewerWhileLoading(t, &sheetSet{list: []*sheet{slowSheet("Data", d.release, io.EOF)}})
	t.Cleanup(func() {
		if d.release != nil {
			close(d.release)
		}
	})
	d.waitFor("the first rows", func() bool { return view.DataRows() == count })
	return d
}

func (d *numberedRows) send(count int) {
	rows := make([][]string, count)
	for i := range rows {
		rows[i] = []string{"row" + I2S(d.sent), I2S(d.sent)}
		d.sent++
	}
	sendRows(d.release, rows...)
}

// sendRows sends rows so that all of them reach the table. The loader hands over
// what it holds when a row comes after a report is due, so the last one waits.
func sendRows(release chan<- []string, rows ...[]string) {
	for _, row := range rows[:len(rows)-1] {
		release <- row
	}
	time.Sleep(intakeReportInterval + 20*time.Millisecond)
	release <- rows[len(rows)-1]
}

func (d *numberedRows) finish() {
	d.t.Helper()
	close(d.release)
	d.release = nil
	d.waitLoaded("Data")
}

func numbers(from, to int) (out []string) {
	step := 1
	if to < from {
		step = -1
	}
	for n := from; n != to+step; n += step {
		out = append(out, I2S(n))
	}
	return out
}

func startTable(t *testing.T, rows ...[]string) *viewerUnderTest {
	t.Helper()
	return startViewer(t, &sheetSet{list: []*sheet{fixedSheet("Data", rows...)}})
}

// With rows on screen but no column yet, a column key reached for column -1:
// 'i' crashed.
func TestView_ColumnKeysWaitForARequestedColumn(t *testing.T) {
	v := startTable(t, []string{"a"}, []string{"1"}, []string{"2"})
	v.on(func() {
		if err := view.ConfigureColumns([]int{9}, nil); err != nil {
			t.Error(err)
		}
	})
	for _, key := range []any{'i', 's', 'S', 't', 'W', 'f', 'r', 'x', '/', 'l', 'w', '$', tcell.KeyEnter} {
		v.press(key)
		v.on(func() {
			if app.GetFocus() != bufferTable {
				t.Errorf("%v opened a dialog with no column to act on", key)
			}
			if foot.message != waitingForColumns {
				t.Errorf("%v: the footer says %q", key, foot.message)
			}
		})
	}
	v.press('c') // the way out: choose a column that is there
	v.on(func() {
		if app.GetFocus() == bufferTable {
			t.Error("the column picker did not open")
		}
	})
}

// A filter was worked out once, so rows that arrived later were left out of it
// for good.
func TestView_FilterKeepsUpWithALoad(t *testing.T) {
	d := startNumberedRows(t, 20)
	d.press('f', tcell.KeyTab, "row1", tcell.KeyEnter)
	want := append([]string{"1"}, numbers(10, 19)...)
	if got := d.column(1); !reflect.DeepEqual(got, want) {
		t.Fatalf("the filter shows %v, want %v", got, want)
	}

	d.send(85) // up to row104
	want = append(want, numbers(100, 104)...)
	d.waitFor("the new matching rows", func() bool { return reflect.DeepEqual(shownColumn(1), want) })
	d.finish()
	if got := d.column(1); !reflect.DeepEqual(got, want) {
		t.Errorf("once loaded the filter shows %v, want %v", got, want)
	}
}

// Types were unknown until a load ended, so "> 5" fell back to "contains 5" and
// showed the one row it should have hidden.
func TestView_ComparisonWorksWhileLoading(t *testing.T) {
	d := startNumberedRows(t, 20)
	d.on(func() { applyFilter(t, view, 1, FilterOptions{Query: "5", Operator: opGT}) })
	if got, want := d.column(1), numbers(6, 19); !reflect.DeepEqual(got, want) {
		t.Errorf("n > 5 shows %v, want %v", got, want)
	}
	d.send(10)
	d.finish()
	if got, want := d.column(1), numbers(6, 29); !reflect.DeepEqual(got, want) {
		t.Errorf("once loaded n > 5 shows %v, want %v", got, want)
	}
}

// Detection at the end of a load settles what the first rows could not, and the
// filter has to follow it.
func TestView_FilterFollowsACorrectedType(t *testing.T) {
	release := make(chan []string, 1000)
	release <- []string{"n"}
	go sendRows(release, slices.Repeat([][]string{{"unknown"}}, 12)...)
	v := startViewerWhileLoading(t, &sheetSet{list: []*sheet{slowSheet("Data", release, io.EOF)}})
	v.waitFor("the first rows", func() bool { return view.DataRows() == 12 })
	v.on(func() { applyFilter(t, view, 0, FilterOptions{Query: "5", Operator: opGT}) })
	for n := range 400 {
		release <- []string{I2S(n)}
	}
	close(release)
	v.waitLoaded("Data")
	// Too few of the sampled cells are numbers for the column to be one.
	v.on(func() {
		if got := view.ColType(0); got != colTypeStr {
			t.Fatalf("setup: the column is %s", type2name(got))
		}
	})
	v.press('t')
	if got, want := v.column(0), numbers(6, 399); !reflect.DeepEqual(got, want) {
		t.Errorf("as numbers, n > 5 shows %d rows from %v, want %d", len(got), got[:min(3, len(got))], len(want))
	}
}

// A filter that matched nothing was refused even while the rows it would match
// were still to come.
func TestView_FilterWithNoMatchesYetWaitsForTheLoad(t *testing.T) {
	d := startNumberedRows(t, 20)
	d.press('f', tcell.KeyTab, "row25", tcell.KeyEnter)
	if got := d.column(1); len(got) != 0 {
		t.Errorf("the filter shows %v before anything matches", got)
	}
	d.send(10)
	d.waitFor("the matching row", func() bool { return reflect.DeepEqual(shownColumn(1), []string{"25"}) })
	d.finish()
	if got := d.column(1); !reflect.DeepEqual(got, []string{"25"}) {
		t.Errorf("once loaded the filter shows %v", got)
	}
}

func TestView_FilterThatNeverMatchesIsRemovedWhenLoaded(t *testing.T) {
	for _, header := range []int{0, -1} {
		d := startNumberedRows(t, 20)
		d.on(func() {
			applyFreezeMode(view.table, header)
			applyFilter(t, view, 0, FilterOptions{Query: "row1", Operator: opContains})
			applyFilter(t, view, 1, FilterOptions{Query: "nothing", Operator: opContains})
			if view.FilterCount() != 2 {
				t.Errorf("%d filters are on, want both", view.FilterCount())
			}
		})
		d.finish()
		if got, want := d.column(1), append([]string{"1"}, numbers(10, 19)...); !reflect.DeepEqual(got, want) {
			t.Errorf("header %d: the table shows %v, want the earlier filter's %v", header, got, want)
		}
		d.on(func() {
			if _, there := view.FilterAt(0); !there || view.FilterCount() != 1 {
				t.Errorf("header %d: the wrong filter was removed", header)
			}
			if !strings.Contains(foot.message, "No rows match") {
				t.Errorf("header %d: the footer says %q", header, foot.message)
			}
		})
	}
}

// With no header there is no row left to keep the keys working on.
func TestView_AnEmptyFilteredTableCanBeReset(t *testing.T) {
	d := startNumberedRows(t, 20)
	d.on(func() {
		applyFreezeMode(view.table, -1)
		applyFilter(t, view, 0, FilterOptions{Query: "nothing", Operator: opContains})
		bufferTable.Select(0, 0)
	})
	d.press('i', tcell.KeyEsc, 's', 'n', 'r')
	d.on(func() {
		if view.Filtered() {
			t.Error("r did not remove the filter")
		}
	})
}

// The type picked with 't' was replaced by detection when the load ended.
func TestView_ChosenTypeOutlivesTheLoad(t *testing.T) {
	d := startNumberedRows(t, 20)
	var chosen ColumnType
	d.on(func() {
		bufferTable.Select(1, 1)
		for view.ColType(1) != colTypeStr {
			view.CycleColType(1)
		}
		chosen = view.ColType(1)
	})
	d.send(40)
	d.finish()
	d.on(func() {
		if got := view.ColType(1); got != chosen {
			t.Errorf("the column became %s", type2name(got))
		}
	})
}

// Sorting left the matches where they had been, on other rows' cells.
func TestView_SortFindsTheMatchesAgain(t *testing.T) {
	v := startTable(t, []string{"name", "n"}, []string{"pear", "3"}, []string{"apple", "1"}, []string{"pear", "2"})
	v.press('/', "pear", tcell.KeyEnter, 'n')
	v.on(func() { bufferTable.Select(1, 1) })
	v.press('s')
	v.on(func() {
		for row, want := range []bool{false, false, true, true} {
			if got, _ := view.MatchAt(row, 0); got != want {
				t.Errorf("row %d highlighted = %v, want %v", row, got, want)
			}
		}
		if match, _ := view.CurrentMatch(); match.Row != 2 || view.MatchIndex() != 1 {
			t.Errorf("the current match is %d, on row %d; want the first", view.MatchIndex(), match.Row)
		}
		if row, col := bufferTable.GetSelection(); row != 1 || col != 1 {
			t.Errorf("sorting moved the cursor to %d, %d", row, col)
		}
	})
}

func TestView_MatchesGrowWithALoad(t *testing.T) {
	d := startNumberedRows(t, 20)
	d.press('/', "1", tcell.KeyEnter, 'n', 'n') // name column: row1, row10, row11
	current := func() (value string, index, count int) {
		match, _ := view.CurrentMatch()
		value, _ = view.Cell(match.Row, match.Col)
		return value, view.MatchIndex(), view.MatchCount()
	}
	d.on(func() {
		if value, index, count := current(); value != "row11" || index != 3 || count != 22 {
			t.Errorf("before: %s is match %d of %d", value, index, count)
		}
	})
	d.send(2) // row20 and row21
	d.waitFor("the new matches", func() bool { return view.MatchCount() == 24 })
	d.finish()
	d.on(func() {
		if value, index, count := current(); value != "row11" || index != 3 || count != 24 {
			t.Errorf("after: %s is match %d of %d", value, index, count)
		}
	})
}

// A sort made under a filter was lost with the filter.
func TestView_SortOutlivesAFilter(t *testing.T) {
	v := startTable(t, []string{"name", "n"}, []string{"pear", "3"}, []string{"apple", "1"}, []string{"fig", "2"}, []string{"plum", "4"})
	v.press('f', tcell.KeyTab, "p", tcell.KeyEnter, 'l', 'S')
	if got, want := v.column(1), []string{"4", "3", "1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sorted under the filter: %v, want %v", got, want)
	}
	v.press('h', 'r')
	if got, want := v.column(1), numbers(4, 1); !reflect.DeepEqual(got, want) {
		t.Errorf("without the filter: %v, want %v", got, want)
	}
}

// Rows that arrived after a sort stayed unsorted at the bottom.
func TestView_SortIsAppliedAgainOnceLoaded(t *testing.T) {
	for _, moved := range []bool{true, false} {
		d := startNumberedRows(t, 20)
		d.on(func() { bufferTable.Select(0, 1) })
		if !moved {
			d.on(func() { userMovedCursor = false })
		}
		d.press('S')
		if moved {
			d.on(func() { bufferTable.Select(3, 1) }) // on 17
		}
		d.send(5)
		want := append(numbers(19, 0), numbers(20, 24)...)
		d.waitFor("the new rows, at the bottom", func() bool { return reflect.DeepEqual(shownColumn(1), want) })
		d.finish()
		if got, want := d.column(1), numbers(24, 0); !reflect.DeepEqual(got, want) {
			t.Errorf("once loaded: %v, want %v", got, want)
		}
		d.on(func() {
			row, _ := bufferTable.GetSelection()
			if moved && row != 8 {
				t.Errorf("the cursor is on row %d, and the row it was on went to 8", row)
			}
			if !moved && row != 0 {
				t.Errorf("the cursor left the top for row %d", row)
			}
		})
	}
}

// 't' changed what a column means without looking again at what depended on it.
func TestView_ChangingATypeAppliesItToTheFilterAndTheSort(t *testing.T) {
	v := startTable(t, []string{"n"}, []string{"10"}, []string{"9"}, []string{"x5"}, []string{"100"}, []string{"y"}, []string{"5"})
	v.on(func() {
		if got := view.ColType(0); got != colTypeStr {
			t.Fatalf("setup: the column is %s", type2name(got))
		}
	})
	v.press('s')
	if got, want := v.column(0), []string{"10", "100", "5", "9", "x5", "y"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("as text: %v, want %v", got, want)
	}
	v.on(func() { applyFilter(t, view, 0, FilterOptions{Query: "5", Operator: opGTE}) })
	if got, want := v.column(0), []string{"5", "x5"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("as text, >= 5 is contains 5: %v, want %v", got, want)
	}
	v.press('t')
	if got, want := v.column(0), []string{"5", "9", "10", "100"}; !reflect.DeepEqual(got, want) {
		t.Errorf("as numbers: %v, want %v", got, want)
	}
	v.press('t') // no cell is a date, so nothing can match
	v.on(func() {
		if view.Filtered() || view.DataRows() != 6 {
			t.Errorf("the filter that matches nothing stayed, leaving %d rows", view.DataRows())
		}
		if !strings.Contains(foot.message, "No rows match") {
			t.Errorf("the footer says %q", foot.message)
		}
	})
}

// A column kept the alignment of the type it used to have.
func TestView_ChangingATypeRealignsTheColumn(t *testing.T) {
	v := startTable(t, []string{"n"}, []string{"1"}, []string{"2"})
	for range 3 {
		v.on(func() {
			view.CycleColType(0)
			if right := view.Layout(0).rightAlign; right != (view.ColType(0) != colTypeStr) {
				t.Errorf("a %s column is right-aligned = %v", type2name(view.ColType(0)), right)
			}
		})
	}
}

// A pattern that does not compile closed the form and was reported as finding
// nothing.
func TestView_InvalidPatternKeepsTheFormOpen(t *testing.T) {
	v := startTable(t, []string{"name"}, []string{"pear"}, []string{"fig"})
	regexByHand := map[string][]any{
		"search": {'/', "(", tcell.KeyTab, ' ', tcell.KeyBacktab, tcell.KeyEnter},
		"filter": {'f', tcell.KeyEnter, tcell.KeyDown, tcell.KeyDown, tcell.KeyDown, tcell.KeyDown, tcell.KeyEnter, tcell.KeyTab, "(", tcell.KeyEnter},
	}
	for form, keys := range regexByHand {
		v.press(keys...)
		if text := v.text(); !strings.Contains(text, "missing closing )") || strings.Contains(text, "(?i)") {
			t.Errorf("the %s form does not say what is wrong:\n%s", form, text)
		}
		v.press("fig)", tcell.KeyEnter) // mend it
		v.on(func() {
			if app.GetFocus() != bufferTable {
				t.Errorf("the %s form stayed open on a good pattern", form)
			}
		})
	}
	v.on(func() {
		if view.DataRows() != 1 || view.MatchCount() != 1 {
			t.Errorf("%d rows and %d matches, want one of each", view.DataRows(), view.MatchCount())
		}
	})
}

// A load that ends while another sheet is on screen still has its own view to
// settle.
func TestView_SettlesOffScreen(t *testing.T) {
	release := make(chan []string, 100)
	release <- []string{"n"}
	v := startViewer(t, &sheetSet{list: []*sheet{
		fixedSheet("First", []string{"a"}, []string{"1"}),
		slowSheet("Slow", release, io.EOF),
	}})
	v.press(tcell.KeyTab)
	rows := [][]string{}
	for _, n := range numbers(0, 19) {
		rows = append(rows, []string{n})
	}
	sendRows(release, rows...)
	v.waitFor("the first rows", func() bool { return view.DataRows() == 20 })
	v.press('S', 'j', 'j')
	v.on(func() { applyFilter(t, view, 0, FilterOptions{Query: "1", Operator: opContains}) })
	v.press(tcell.KeyTab)
	release <- []string{"21"}
	release <- []string{"22"}
	close(release)
	v.waitFor("the other sheet to load", func() bool { _, _, _, done := sheets.list[1].progress.Snapshot(); return done })
	v.press(tcell.KeyTab)
	want := append(append([]string{"21"}, numbers(19, 10)...), "1")
	if got := v.column(0); !reflect.DeepEqual(got, want) {
		t.Errorf("the sheet shows %v, want %v", got, want)
	}
}

// The row viewer counted rows by itself, so once a load ended and the rows
// were sorted or filtered again it stepped to unrelated ones, or off the end.
func TestView_RowViewerStaysOnItsRow(t *testing.T) {
	d := startNumberedRows(t, 20)
	d.on(func() { bufferTable.Select(1, 1) })
	d.press('S', 'j', 'j', tcell.KeyEnter) // on 17, after 19 and 18
	reader := func() (text string) {
		d.on(func() { text = app.GetFocus().(*tview.TextView).GetText(true) })
		return text
	}
	if text := reader(); !strings.Contains(text, "row17") {
		t.Fatalf("setup: the viewer shows %q", text)
	}
	d.send(5)
	d.finish()
	d.press('n')
	if text := reader(); !strings.Contains(text, "row16") {
		t.Errorf("after row17 comes %q, want row16", text)
	}

	// Fewer rows than there were when it opened.
	d.on(func() { applyFilter(t, view, 0, FilterOptions{Query: "row16", Operator: opEquals}) })
	d.press('p', 'n', 'n')
	if text := reader(); !strings.Contains(text, "row16") {
		t.Errorf("the only row left is row16, and the viewer shows %q", text)
	}
}

// Rows were on screen as soon as the loader had them, and columns only once the
// view had looked again, so for a moment a sheet had rows and nothing in them.
func TestView_RowsAndColumnsAppearTogether(t *testing.T) {
	b := createNewBuffer()
	v := NewViewState(b)
	table := v.BeginLoad()
	if err := table.appendRows([][]string{{"a", "b"}, {"1", "2"}}, false); err != nil {
		t.Fatal(err)
	}
	if rows, cols := v.Dims(); rows != 0 || cols != 0 {
		t.Errorf("before the view took them in there are %d rows and %d columns", rows, cols)
	}
	v.RowsArrived()
	if rows, cols := v.Dims(); rows != 2 || cols != 2 {
		t.Errorf("after it did there are %d rows and %d columns", rows, cols)
	}
}

// ============================================================
// The footer owns its text
// ============================================================

// bottomLine is the footer as painted.
func (v *viewerUnderTest) bottomLine() string {
	v.t.Helper()
	lines := strings.Split(strings.TrimRight(v.text(), "\n"), "\n")
	return lines[len(lines)-1]
}

// The count of rows stayed at the whole table's under a filter, and a message
// of any length was painted over it.
func TestFooter_ShowsTheCountAndTheMessageSideBySide(t *testing.T) {
	v := startTable(t, []string{"name", "n"}, []string{"pear", "3"}, []string{"apple", "1"}, []string{"fig", "2"})
	v.press('f', tcell.KeyTab, "pear", tcell.KeyEnter)
	for _, width := range []int{120, 100, 90} {
		v.on(func() { v.screen.SetSize(width, 30) })
		line := v.bottomLine()
		for _, part := range []string{"book.xlsx  1 of 3×2", "Filtered: 1 rows match", "c1/2"} {
			if !strings.Contains(line, part) {
				t.Errorf("at %d columns the footer lacks %q:\n%s", width, part, line)
			}
		}
	}
	v.press('r')
	if line := v.bottomLine(); !strings.Contains(line, "book.xlsx  3×2") {
		t.Errorf("without the filter the footer is\n%s", line)
	}
}

// While a file loaded, the progress took the place of any message within 20 ms.
func TestFooter_MessageOutlastsTheProgress(t *testing.T) {
	d := startNumberedRows(t, 20)
	d.press('f', tcell.KeyTab, "row1", tcell.KeyEnter)
	time.Sleep(10 * progressRefreshInterval)
	if line := d.bottomLine(); !strings.Contains(line, "Filtered: 11 rows match") {
		t.Errorf("200 ms later the message is gone:\n%s", line)
	}
	d.press('j')
	if line := d.bottomLine(); !strings.Contains(line, "%") {
		t.Errorf("after a key the progress is not back:\n%s", line)
	}
	d.finish()
	if line := d.bottomLine(); !strings.Contains(line, "Loaded 20 rows") {
		t.Errorf("once loaded the footer is\n%s", line)
	}
}

// Nothing else repaints the screen once a load has ended, so what was said near
// its end would stay until the next key.
func TestFooter_MessageGivesWayAfterTheLoadToo(t *testing.T) {
	d := startNumberedRows(t, 20)
	d.press('f', tcell.KeyTab, "row1", tcell.KeyEnter)
	d.finish()
	if line := d.bottomLine(); !strings.Contains(line, "Filtered: 11 rows match") {
		t.Errorf("the end of the load took the message away:\n%s", line)
	}
	time.Sleep(messageTime + 20*progressRefreshInterval)
	done := make(chan string)
	go app.QueueUpdate(func() { done <- d.painted() }) // as it is, without painting it
	if text := <-done; !strings.Contains(text, "Loaded 20 rows") {
		t.Errorf("the message is still there:\n%s", text)
	}
}

// A filter can be removed by the end of a load while another sheet is on screen.
func TestFooter_SaysWhatHappenedOffScreen(t *testing.T) {
	release := make(chan []string, 100)
	v := startViewer(t, &sheetSet{list: []*sheet{
		fixedSheet("First", []string{"a"}, []string{"1"}),
		slowSheet("Slow", release, io.EOF),
	}})
	v.press(tcell.KeyTab)
	rows := [][]string{{"n"}}
	for _, n := range numbers(0, 19) {
		rows = append(rows, []string{n})
	}
	sendRows(release, rows...)
	v.waitFor("the first rows", func() bool { return view.DataRows() == 20 })
	v.press('f', tcell.KeyTab, "none", tcell.KeyEnter, tcell.KeyTab)
	close(release)
	v.waitFor("the other sheet to load", func() bool { return !sheets.list[1].view.Loading() })
	if text := v.text(); strings.Contains(text, "No rows match") {
		t.Errorf("the other sheet's news is on this one:\n%s", text)
	}
	v.press(tcell.KeyTab)
	if line := v.bottomLine(); !strings.Contains(line, "No rows match, so the filter was removed") {
		t.Errorf("back on the sheet the footer is\n%s", line)
	}
}

// The help described ways to combine filters that do not exist.
func TestHelp_DescribesOnlyFiltersThatExist(t *testing.T) {
	for _, word := range []string{"OR:", "AND:", "ROR:"} {
		if strings.Contains(getHelpContent(), word) {
			t.Errorf("the help describes %s", word)
		}
	}
}

// ============================================================
// Column statistics
// ============================================================

// statsOf opens the statistics of a column and returns what the panel lists.
func statsOf(t *testing.T, col int, rows ...[]string) map[string]string {
	t.Helper()
	v := startTable(t, rows...)
	v.on(func() { bufferTable.Select(0, col) })
	v.press('i')
	listed := map[string]string{}
	v.on(func() {
		table := app.GetFocus().(*tview.Table)
		for r := range table.GetRowCount() {
			listed[table.GetCell(r, 0).Text] = table.GetCell(r, 1).Text
		}
	})
	return listed
}

func checkStats(t *testing.T, got map[string]string, want ...string) {
	t.Helper()
	for i := 0; i < len(want); i += 2 {
		if got[want[i]] != want[i+1] {
			t.Errorf("%s is %q, want %q", want[i], got[want[i]], want[i+1])
		}
	}
}

// The statistics had their own idea of a number, and counted as missing what
// detection and sorting read.
func TestStats_ReadNumbersAsSortingDoes(t *testing.T) {
	got := statsOf(t, 0, []string{"n"}, []string{"1,234"}, []string{" 5"}, []string{"1_000"}, []string{"7"})
	checkStats(t, got, "Valid numbers", "4", "Missing/Invalid", "0", "Sum", "2246", "Max", "1234")
}

// A short row of a text file is padded with NaN, which passed for a number and
// turned every figure of the column into NaN. So did a nan in the file.
func TestStats_MissingNumbersStayOut(t *testing.T) {
	for _, missing := range []string{"NaN", "nan", "NULL", "n/a", "Na", " ", ""} {
		got := statsOf(t, 0, []string{"n"}, []string{"1"}, []string{missing}, []string{"3"})
		t.Run(missing, func(t *testing.T) {
			checkStats(t, got, "Valid numbers", "2", "Missing/Invalid", "1", "Mean", "2", "Sum", "4", "Max", "3")
		})
	}
}

// Statistics of text counted only blanks as missing.
func TestStats_OneListOfMissingValues(t *testing.T) {
	got := statsOf(t, 0, []string{"s"}, []string{"x"}, []string{"NA"}, []string{"NA"}, []string{"null"}, []string{""}, []string{" na "}, []string{"x"}, []string{"y"})
	checkStats(t, got, "Total values", "8", "Empty/Missing", "5", "NA", "2 (25%)")
}

// A column of numbers with enough NULLs in it was taken for text.
func TestDetection_MissingValuesInAnyCapitals(t *testing.T) {
	v := viewOf(t, []string{"n"}, []string{"1"}, []string{"NULL"}, []string{"nan"}, []string{"n/a"}, []string{"Null"}, []string{"2"})
	if got := v.ColType(0); got != colTypeFloat {
		t.Errorf("the column is %s, want Num", type2name(got))
	}
}

// Nothing is above or below NaN, so one of them left the rows around it unsorted.
func TestSort_NaNInAnyCapitalsLeavesTheNumbersInOrder(t *testing.T) {
	v := startTable(t, []string{"n"}, []string{"3"}, []string{"nan"}, []string{"1"}, []string{"NAN"}, []string{"2"})
	for key, want := range map[rune][]string{'s': {"1", "2", "3"}, 'S': {"3", "2", "1"}} {
		v.press(key)
		numbers := slices.DeleteFunc(v.column(0), isMissing)
		if !reflect.DeepEqual(numbers, want) {
			t.Errorf("%c leaves the numbers as %v, want %v", key, numbers, want)
		}
	}
}

// Quartiles of a single number came out as NaN.
func TestStats_OneNumberIsItsOwnQuartile(t *testing.T) {
	got := statsOf(t, 0, []string{"n"}, []string{"42"})
	checkStats(t, got, "Q1 (25%)", "42", "Q2 (50%)", "42", "Q3 (75%)", "42", "IQR", "0")
}

// A long value was cut at a byte, which could be the middle of a character.
func TestStats_LongValuesAreCutBetweenCharacters(t *testing.T) {
	long := strings.Repeat("長い値", 20)
	for label := range statsOf(t, 0, []string{"s"}, []string{long}, []string{"x"}) {
		if !utf8.ValidString(label) {
			t.Errorf("the panel lists %q", label)
		}
	}
}

// ============================================================
// Loading text
// ============================================================

// loadNamed loads text as the contents of a file called name, compressed if the
// name says so.
func loadNamed(t *testing.T, name, text string, cfg IntakeConfig) ([][]string, error) {
	t.Helper()
	var contents bytes.Buffer
	if strings.HasSuffix(strings.ToLower(name), ".gz") {
		gz := gzip.NewWriter(&contents)
		if _, err := gz.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		contents.WriteString(text)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, contents.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	source, err := openFileSource(path)
	if err != nil {
		t.Fatal(err)
	}
	b := createNewBuffer()
	err = Intake{Source: source, Config: cfg}.Into(b)
	return b.cont, err
}

// A line break inside a quoted field split its row in two, and the pieces were
// shown as rows of their own. A stray quote must still not swallow what follows.
func TestIntake_QuotedFieldMayHoldLineBreaks(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		cfg        IntakeConfig
		want       [][]string
	}{
		{name: "two lines", text: "id,note,n\n1,\"two\nlines\",5\n2,ok,6\n",
			want: [][]string{{"id", "note", "n"}, {"1", "two\nlines", "5"}, {"2", "ok", "6"}}},
		{name: "Windows line ends", text: "id,note\r\n1,\"two\r\nlines\"\r\n2,ok\r\n",
			want: [][]string{{"id", "note"}, {"1", "two\nlines"}, {"2", "ok"}}},
		{name: "blank line, separator and doubled quotes inside", text: "id,note\n1,\"a \"\"b\"\"\n\nc,d\"\n2,ok\n",
			want: [][]string{{"id", "note"}, {"1", "a \"b\"\n\nc,d"}, {"2", "ok"}}},
		{name: "two such fields in a row", text: "a,b\n\"1\n2\",\"3\n4\"\n5,6\n",
			want: [][]string{{"a", "b"}, {"1\n2", "3\n4"}, {"5", "6"}}},
		{name: "a skipped prefix inside", text: "id,note\n#gone,x\n1,\"a\n#kept\"\n",
			cfg:  IntakeConfig{SkipPrefix: []string{"#"}},
			want: [][]string{{"id", "note"}, {"1", "a\n#kept"}}},
		{name: "counted as one row", text: "id,note\n1,\"a\nb\"\n2,c\n3,d\n",
			cfg:  IntakeConfig{MaxLines: 3},
			want: [][]string{{"id", "note"}, {"1", "a\nb"}, {"2", "c"}}},
		{name: "never closed", text: "id,note\n1,\"open\n2,b\n3,c\n",
			want: [][]string{{"id", "note"}, {"1", "open"}, {"2", "b"}, {"3", "c"}}},
		{name: "another field's quote is no end", text: "id,note\n1,\"open\n2,\"b\"\n3,c\n",
			want: [][]string{{"id", "note"}, {"1", "open"}, {"2", "b"}, {"3", "c"}}},
		{name: "a quote within a field", text: "id,note\n1,5\" pipe\n2,6\" pipe\n",
			want: [][]string{{"id", "note"}, {"1", "5\" pipe"}, {"2", "6\" pipe"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := loadNamed(t, "notes.csv", tc.text, tc.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}

	t.Run("anywhere in a long file", func(t *testing.T) {
		var text strings.Builder
		text.WriteString("id|note\n")
		var want [][]string
		want = append(want, []string{"id", "note"})
		for i := range 5000 {
			id, note := strconv.Itoa(i), "plain"
			switch i % 7 {
			case 3:
				note = "first\nsecond " + id
			case 5:
				note = "\"stray " + id
			}
			if i%7 == 3 {
				fmt.Fprintf(&text, "%s|\"%s\"\n", id, note)
			} else {
				fmt.Fprintf(&text, "%s|%s\n", id, note)
			}
			want = append(want, []string{id, strings.TrimPrefix(note, "\"")})
		}
		// The separator has to be found too, from lines that are not whole rows.
		got, err := loadNamed(t, "notes.txt", text.String(), IntakeConfig{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("%d rows, want %d", len(got), len(want))
		}
		for i := range want {
			if !reflect.DeepEqual(got[i], want[i]) {
				t.Fatalf("row %d is %q, want %q", i, got[i], want[i])
			}
		}
	})

	// The reader reuses its memory, so a row may begin in what is about to go.
	t.Run("across the read buffer", func(t *testing.T) {
		var text strings.Builder
		text.WriteString("id,note\n")
		const rows = 120_000
		for i := range rows {
			fmt.Fprintf(&text, "%d,\"the first line of note %d\nand its second\"\n", i, i)
		}
		if text.Len() < 4*intakeScanBuffer {
			t.Fatalf("%d bytes do not fill the buffer often enough", text.Len())
		}
		got, err := loadNamed(t, "notes.csv", text.String(), IntakeConfig{})
		if err != nil || len(got) != rows+1 {
			t.Fatalf("%d rows, %v; want %d", len(got), err, rows+1)
		}
		for i, row := range got[1:] {
			if want := fmt.Sprintf("the first line of note %d\nand its second", i); row[0] != strconv.Itoa(i) || row[1] != want {
				t.Fatalf("row %d is %q", i, row)
			}
		}
	})
}

// Excel starts a "CSV UTF-8" file with a byte order mark. It became part of the
// first column's name, and kept a quoted one in its quotes.
func TestIntake_LeavesOutTheByteOrderMark(t *testing.T) {
	want := [][]string{{"name", "n"}, {"x", "1"}}
	for _, tc := range []struct {
		name, text string
		cfg        IntakeConfig
	}{
		{"plain", "\ufeffname,n\nx,1\n", IntakeConfig{}},
		{"quoted", "\ufeff\"name\",n\nx,1\n", IntakeConfig{}},
		{"after a skipped line", "\ufeff#note\nname,n\nx,1\n", IntakeConfig{SkipPrefix: []string{"#"}}},
	} {
		got, err := loadNamed(t, "data.csv", tc.text, tc.cfg)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q, %v; want %q", tc.name, got, err, want)
		}
	}
}

// A separator outside ASCII was compared with single bytes: '│' never matched,
// and '§' left half of itself behind.
func TestIntake_SeparatorOutsideASCII(t *testing.T) {
	for _, sep := range []rune{'§', '│', '，'} {
		text := strings.ReplaceAll("a|é§x|c\n1|\"2\"|3\n", "|", string(sep))
		want := [][]string{{"a", "é§x", "c"}, {"1", "2", "3"}}
		if sep == '§' {
			want[0] = []string{"a", "é", "x", "c"}
			want[1] = append(want[1], "NaN")
		}
		got, err := loadNamed(t, "data.txt", text, IntakeConfig{Sep: sep})
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%c: %q, %v; want %q", sep, got, err, want)
		}
	}
}

// The name gave the separator only when it ended in exactly ".csv" or ".tsv",
// and then whatever the file held: one with semicolons, as Excel writes where
// decimals take a comma, opened as a single column.
func TestIntake_TheNameHintsAtTheSeparator(t *testing.T) {
	people := "name\nJohn Smith\nMary Jones\n"
	for _, tc := range []struct {
		name, text string
		columns    int
	}{
		{"one.csv", people, 1},
		{"one.CSV", people, 1},
		{"one.csv.gz", people, 1},
		{"one.CSV.GZ", people, 1},
		{"two.TSV", "a\tb c\n1\t2 3\n", 2},
		{"euro.csv", "item;size;price\npear;M;1,50\nfig;S;2,25\n", 3},
		{"euro.csv.gz", "item;size;price\npear;M;1,50\nfig;S;2,25\n", 3},
		{"ragged.csv", "a,b|c\n1,2|3,4\n5|6\n", 3},
		{"tags.csv", "name\nred;green\nblue;black\n", 1},
	} {
		got, err := loadNamed(t, tc.name, tc.text, IntakeConfig{})
		if err != nil || len(got) == 0 || len(got[len(got)-1]) != tc.columns {
			t.Errorf("%s: %q, %v; want %d columns", tc.name, got, err, tc.columns)
		}
	}
}

// What went wrong while reading the first lines was reported as a separator that
// could not be identified.
func TestIntake_ReportsWhyItCannotRead(t *testing.T) {
	_, err := loadNamed(t, "data.txt", strings.Repeat("x", intakeScanBuffer+5)+"|2\n1|2\n", IntakeConfig{})
	if err == nil || !strings.Contains(err.Error(), "line is longer than") {
		t.Errorf("a line too long gives %v", err)
	}
	broken := errors.New("the disk is gone")
	err = loadReaderInto(io.MultiReader(strings.NewReader("one\n"), iotest.ErrReader(broken)), createNewBuffer())
	if !errors.Is(err, broken) {
		t.Errorf("a failing reader gives %v", err)
	}
}

// The row number was one too low without a frozen header, and a row with too
// many columns was said to lack some.
func TestIntake_StrictNamesTheRowAndWhatIsWrong(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"a,b\n1,2\n3\n", "Row 3 has a different number of columns: 1, not 2"},
		{"a,b\n1,2,3\n", "Row 2 has a different number of columns: 3, not 2"},
	} {
		for _, freeze := range []int{0, 1} {
			b := createNewBuffer()
			b.setFreeze(freeze, 0)
			err := Intake{Source: pipeSource(strings.NewReader(tc.text)), Config: IntakeConfig{Sep: ',', Strict: true}}.Into(b)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%q with %d frozen rows gives %v, want %q", tc.text, freeze, err, tc.want)
			}
		}
	}
}

// ============================================================
// Command line
// ============================================================

// Run from a script, a scheduler or a loop, standard input is a pipe. ftv read
// that and ignored the file it was given.
func TestResolveInput_ANamedFileComesBeforeStandardInput(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	os.Stdin = read
	t.Cleanup(func() {
		os.Stdin = stdin
		_ = read.Close()
		_ = write.Close()
	})
	args.setDefault()

	for _, tc := range []struct {
		cmdargs []string
		piped   bool
	}{
		{[]string{"../../data/test/test.csv"}, false},
		{nil, true},
		{[]string{"-"}, true},
	} {
		_, piped, err := resolveInput(tc.cmdargs)
		if err != nil || piped != tc.piped {
			t.Errorf("%q: piped %v, %v; want %v", tc.cmdargs, piped, err, tc.piped)
		}
	}
}

// Only the first character of a longer separator was used, without a word.
func TestArgs_SeparatorIsOneCharacter(t *testing.T) {
	for sep, ok := range map[string]bool{"": true, ",": true, `\t`: true, "│": true, "  ": false, "||": false} {
		if err := checkSeparator(sep); (err == nil) != ok {
			t.Errorf("%q: %v", sep, err)
		}
	}
}

// ============================================================
// Sorting and dates
// ============================================================

func bufferWith(t *testing.T, rows [][]string) *Buffer {
	t.Helper()
	b, err := createNewBufferWithData(rows, false)
	if err != nil {
		t.Fatal(err)
	}
	b.setFreeze(1, 0)
	return b
}

// A value that is missing or cannot be read was sorted as zero, in among the
// real ones.
func TestSort_MissingAndUnreadableValuesGoLast(t *testing.T) {
	for _, tc := range []struct {
		name            string
		as              ColumnType
		values, up, dwn []string
	}{
		{"numbers", colTypeFloat, []string{"5", "NA", "-3", "", "oops", "2"},
			[]string{"-3", "2", "5", "NA", "", "oops"}, []string{"5", "2", "-3", "NA", "", "oops"}},
		{"dates", colTypeDate, []string{"2024-01-02", "", "1960-01-01", "soon", "2020-01-01"},
			[]string{"1960-01-01", "2020-01-01", "2024-01-02", "", "soon"}, []string{"2024-01-02", "2020-01-01", "1960-01-01", "", "soon"}},
		{"clock times", colTypeStr, []string{"10:00:00", "", "00:00:05", "100:00:00"},
			[]string{"00:00:05", "10:00:00", "100:00:00", ""}, []string{"100:00:00", "10:00:00", "00:00:05", ""}},
	} {
		rows := [][]string{{"v"}}
		for _, value := range tc.values {
			rows = append(rows, []string{value})
		}
		for _, desc := range []bool{false, true} {
			b := bufferWith(t, rows)
			b.chooseColType(0, tc.as)
			b.SortBy(0, desc)
			want := tc.up
			if desc {
				want = tc.dwn
			}
			if got := tableColumn(b, 0)[1:]; !reflect.DeepEqual(got, want) {
				t.Errorf("%s, descending %v: %q, want %q", tc.name, desc, got, want)
			}
		}
	}
}

// Each date was read on its own, so one column held 13/03/2024 as 13 March and
// 03/04/2024 as 4 March.
func TestDates_AreReadTheSameWayThroughoutAColumn(t *testing.T) {
	dayFirst := [][]string{{"d"}, {"03/04/2024"}, {"25/12/2023"}, {"13/03/2024"}, {"01/05/2024"}, {""}}
	want := []string{"25/12/2023", "13/03/2024", "03/04/2024", "01/05/2024", ""}

	v := startTable(t, dayFirst...)
	v.press('s')
	if got := v.column(0); !reflect.DeepEqual(got, want) {
		t.Errorf("sorted: %q, want %q", got, want)
	}
	v.press('t', 't', 't') // all the way round, back to dates
	if got := v.column(0); !reflect.DeepEqual(got, want) {
		t.Errorf("sorted again under the type chosen: %q, want %q", got, want)
	}
	v.on(func() {
		if name := type2name(view.ColType(0)); name != "Date" {
			t.Errorf("the column's type is %s", name)
		}
		if _, _, err := view.ApplyFilter(0, FilterOptions{Query: "02/04/2024", Operator: opGT}); err != nil {
			t.Error(err)
		}
	})
	if got, want := v.column(0), []string{"03/04/2024", "01/05/2024"}; !reflect.DeepEqual(got, want) {
		t.Errorf("after 2 April: %q, want %q", got, want)
	}

	// Nothing says day first here, or something says month first before it.
	for _, rows := range [][][]string{
		{{"d"}, {"03/04/2024"}, {"01/05/2024"}},
		{{"d"}, {"03/04/2024"}, {"12/25/2023"}, {"01/05/2024"}, {"31/01/2024"}},
	} {
		b := bufferWith(t, rows)
		b.detectAllColumnTypes()
		b.SortBy(0, false)
		got := tableColumn(b, 0)[1:]
		if slices.Index(got, "01/05/2024") > slices.Index(got, "03/04/2024") {
			t.Errorf("not month first: %q", got)
		}
	}
}

// A type picked while rows are still arriving stays picked, but the value that
// settles how its dates are read can come later.
func TestDates_AreSettledByLaterRowsToo(t *testing.T) {
	b := bufferWith(t, [][]string{{"d", "s"}, {"03/04/2024", "1"}})
	b.chooseColType(0, colTypeDate)
	b.chooseColType(1, colTypeStr)
	if err := b.appendRows([][]string{{"25/12/2023", "2"}}, false); err != nil {
		t.Fatal(err)
	}
	b.detectAllColumnTypes()
	if dates, text := b.getColType(0), b.getColType(1); dates != colTypeDayFirst || text != colTypeStr {
		t.Errorf("the types are %v and %v, want %v and %v", dates, text, colTypeDayFirst, colTypeStr)
	}
}

// The value that settles it can be anywhere, not only among those sampled.
func TestDates_OneLateValueSettlesTheOrder(t *testing.T) {
	rows := [][]string{{"d"}}
	for i := range 400 {
		rows = append(rows, []string{fmt.Sprintf("%02d/%02d/2024", i%12+1, i%7+1)})
	}
	rows[130] = []string{"31/01/2024"}
	b := bufferWith(t, rows)
	b.detectAllColumnTypes()
	b.SortBy(0, false)
	got := tableColumn(b, 0)[1:]
	if got[0] != "01/01/2024" || !slices.IsSortedFunc(got, func(a, b string) int {
		return strings.Compare(a[3:5]+a[:2], b[3:5]+b[:2])
	}) {
		t.Errorf("not in order, day first: %q", got)
	}
}

// ============================================================
// Painting
// ============================================================

// Widths were counted in characters, and Chinese, Japanese and Korean ones take
// two cells: their values lost up to half, with room to spare and no mark.
func TestTable_ShowsWideCharactersWhole(t *testing.T) {
	city := "東京都千代田区丸の内"
	long := strings.Repeat("漢字", 40)
	v := startTable(t, []string{"名前", "n"}, []string{city, "1"}, []string{"大阪", "2"})
	if text := v.text(); !strings.Contains(text, city) {
		t.Errorf("the city is cut:\n%s", text)
	}
	v = startTable(t, []string{"名前", "n"}, []string{long + long, "3"})
	text := v.text()
	if strings.Contains(text, long) || !strings.Contains(text, "...") {
		t.Errorf("the long value is not marked as cut:\n%s", text)
	}

	chart := barChart([]barRow{{"大阪", 1, "1"}, {"abcd", 1, "1"}, {"a", 1, "1"}}, 10)
	for _, line := range strings.Split(strings.TrimRight(chart, "\n"), "\n") {
		label, _, _ := strings.Cut(line, "█")
		if got := cellWidth(label); got != 5 {
			t.Errorf("the bar of %q starts at %d, want 5", line, got)
		}
	}
}

// Only the start of a very long value is measured, which must not show.
func TestTruncateText_CutsLongTextAsItDoesShort(t *testing.T) {
	for _, text := range []string{"abcdefghij ", "漢字", "aé漢"} {
		short, long := strings.Repeat(text, 20), strings.Repeat(text, 100_000)
		for _, width := range []int{2, 3, 4, 11, 12, 48} {
			cut := truncateText(long, width)
			if cut != truncateText(short, width) || cellWidth(cut) > width || cellWidth(cut) < width-1 {
				t.Errorf("%q cut to %d is %q", text, width, cut)
			}
		}
	}
}

// A tab was not painted at all, which ran the words on either side together.
func TestTable_PaintsTabsAndLineBreaksAsSpaces(t *testing.T) {
	v := startTable(t, []string{"two\nnames", "n"}, []string{"a\tb", "1"}, []string{"c\nd", "2"}, []string{"e\r\nf", "3"})
	text := v.text()
	for _, want := range []string{" two names ", " a b ", " c d ", " e  f "} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
	v.press('i')
	for _, want := range []string{"Statistics: two names", "a b  "} {
		if text := v.text(); !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
}

// A long column was given the room left over, but its text was still cut at 48
// characters, so the room stayed empty, and 'W' had nothing to limit.
func TestTable_LongTextFillsItsRoomUntilLimited(t *testing.T) {
	note := strings.TrimSpace(strings.Repeat("abcdefghi ", 9))
	v := startTable(t, []string{"text", "n"}, []string{note, "1"}, []string{"x", "2"})
	if text := v.text(); !strings.Contains(text, note) {
		t.Errorf("the text is cut, with room for all of it:\n%s", text)
	}
	v.press('W')
	if text, want := v.text(), " "+note[:defaultWrapWidth-3]+"... │ 1"; !strings.Contains(text, want) {
		t.Errorf("limited, the row does not read %q:\n%s", want, text)
	}
	v.press('W')
	if text := v.text(); !strings.Contains(text, note) {
		t.Errorf("the text is still cut with the limit off:\n%s", text)
	}

	// Two share the room, and no column is pushed off the screen.
	v = startTable(t, []string{"one", "two", "n"}, []string{strings.Repeat("a", 200), strings.Repeat("b", 200), "77"})
	lines := strings.Split(v.text(), "\n")
	if as, bs := strings.Count(lines[1], "a"), strings.Count(lines[1], "b"); as <= maxColumnWidth || as != bs || !strings.Contains(lines[1], "│ 77") {
		t.Errorf("%d and %d characters in %q", as, bs, lines[1])
	}
	// Without room for all columns, each keeps to the usual limit.
	v = startTable(t, []string{"a", "b", "c"}, []string{strings.Repeat("a", 200), strings.Repeat("b", 200), strings.Repeat("c", 200)})
	if line := strings.Split(v.text(), "\n")[1]; strings.Count(line, "a") != maxColumnWidth-3 {
		t.Errorf("no room, yet %q", line)
	}
}

// The mark on a filtered column took the place of the end of its name.
func TestTable_FilterMarkLeavesTheNameReadable(t *testing.T) {
	v := startTable(t, []string{"name", "n"}, []string{"x", "1"}, []string{"y", "2"})
	v.press('f', tcell.KeyTab, "x", tcell.KeyEnter)
	if text := v.text(); !strings.Contains(text, "▼ name ") {
		t.Errorf("the name is cut:\n%s", text)
	}
}

// ============================================================
// Keys, clicks and scrolling
// ============================================================

// Enter on Cancel ran the search or set the filter.
func TestForms_EnterOnCancelCancels(t *testing.T) {
	rows := [][]string{{"name"}, {"pear"}, {"fig"}}
	v := startTable(t, rows...)
	v.press('/', "fig", tcell.KeyTab, tcell.KeyTab, tcell.KeyTab, tcell.KeyTab, tcell.KeyEnter)
	v.on(func() {
		if page, _ := UI.GetFrontPage(); view.Searching() || page != "main" {
			t.Errorf("searching: %v, page %s", view.Searching(), page)
		}
	})
	v.press('f', tcell.KeyTab, "fig", tcell.KeyTab, tcell.KeyTab, tcell.KeyTab, tcell.KeyEnter)
	v.on(func() {
		if page, _ := UI.GetFrontPage(); view.Filtered() || page != "main" {
			t.Errorf("filtered: %v, page %s", view.Filtered(), page)
		}
	})
	// The button beside it still does its work.
	v.press('/', "fig", tcell.KeyTab, tcell.KeyTab, tcell.KeyTab, tcell.KeyEnter)
	v.press('f', tcell.KeyTab, "fig", tcell.KeyTab, tcell.KeyTab, tcell.KeyEnter)
	v.on(func() {
		if !view.Searching() || !view.Filtered() {
			t.Errorf("searching: %v, filtered: %v", view.Searching(), view.Filtered())
		}
	})
}

// click presses and releases the left button, as the terminal reports it.
func (v *viewerUnderTest) click(x, y int) {
	v.t.Helper()
	var clicked bool
	v.on(func() {
		app.SetMouseCapture(func(event *tcell.EventMouse, action tview.MouseAction) (*tcell.EventMouse, tview.MouseAction) {
			clicked = clicked || action == tview.MouseLeftClick || action == tview.MouseLeftDoubleClick
			return event, action
		})
	})
	v.screen.InjectMouse(x, y, tcell.Button1, tcell.ModNone)
	v.screen.InjectMouse(x, y, tcell.ButtonNone, tcell.ModNone)
	v.waitFor("the click", func() bool { return clicked })
}

// A click beside a dialog gave the keys to the table behind it, or to nothing,
// and then no key could close the dialog.
func TestDialogs_AClickAnywhereLeavesTheKeysWorking(t *testing.T) {
	for name, key := range map[string]any{"search": '/', "filter": 'f', "statistics": 'i', "help": '?', "columns": 'c', "row": tcell.KeyEnter} {
		t.Run(name, func(t *testing.T) {
			v := startTable(t, []string{"name", "n"}, []string{"pear", "1"}, []string{"fig", "2"})
			hint := 0
			for y := 1; y < 30; y += 4 {
				for x := 2; x < 120; x += 29 {
					v.press(key)
					if name == "statistics" && hint == 0 {
						for line, text := range strings.Split(v.text(), "\n") {
							if strings.Contains(text, "Esc to close") {
								hint = line
							}
						}
						v.click(60, hint)
					}
					v.click(x, y)
					v.press(tcell.KeyEscape)
					v.on(func() {
						if page, _ := UI.GetFrontPage(); page != "main" || app.GetFocus() != tview.Primitive(bufferTable) {
							t.Fatalf("after a click at %d,%d and Esc: page %s, focus on %T", x, y, page, app.GetFocus())
						}
						if row, _ := bufferTable.GetSelection(); row > 1 {
							t.Fatalf("the click at %d,%d reached the table", x, y)
						}
					})
				}
			}
		})
	}
}

// The second of two quick clicks was taken for a double one and did nothing.
func TestTable_AnswersToQuickClicks(t *testing.T) {
	v := startTable(t, []string{"a", "b"}, []string{"1", "2"}, []string{"3", "4"})
	for _, row := range []int{1, 2, 1, 2} {
		v.click(1, row)
		v.on(func() {
			if got, _ := view.Cursor(); got != row {
				t.Errorf("a click on row %d leaves the cursor on row %d", row, got)
			}
		})
	}
}

// A click below the last row or beside the last column took the cursor to the
// header, and the footer to column 0.
func TestTable_AClickOnNothingLeavesTheCursor(t *testing.T) {
	v := startTable(t, []string{"a", "b"}, []string{"1", "2"}, []string{"3", "4"})
	v.press('j', 'j', 'l')
	for _, at := range [][2]int{{1, 15}, {80, 1}, {80, 20}} {
		v.click(at[0], at[1])
		v.on(func() {
			tableRow, tableCol := bufferTable.GetSelection()
			if row, col := view.Cursor(); row != 2 || col != 1 || tableRow != 2 || tableCol != 1 {
				t.Errorf("after a click at %v the cursor is at %d,%d and the table's at %d,%d", at, row, col, tableRow, tableCol)
			}
		})
	}
	v.click(1, 1)
	v.on(func() {
		if row, col := view.Cursor(); row != 1 || col != 0 {
			t.Errorf("a click on a cell leaves the cursor at %d,%d", row, col)
		}
	})
}

// A table that had not filled the screen, or was at its end, followed the rows
// still arriving and left the cursor behind.
func TestTable_KeepsTheCursorOnScreenWhileRowsArrive(t *testing.T) {
	for _, key := range []rune{'j', 'G'} {
		d := startNumberedRows(t, 12)
		d.press(key)
		var before int
		d.on(func() { before, _ = bufferTable.GetSelection() })
		d.send(200)
		d.waitFor("more rows", func() bool { return view.DataRows() == 212 })
		d.on(func() {})
		d.on(func() {
			row, _ := bufferTable.GetSelection()
			offset, _ := bufferTable.GetOffset()
			_, _, _, height := bufferTable.GetInnerRect()
			if row != before || row <= offset || row >= offset+height {
				t.Errorf("after %c the cursor went from row %d to %d, with rows %d to %d on screen", key, before, row, offset+1, offset+height-1)
			}
		})
		d.finish()
	}
}

// ============================================================
// Whole review
// ============================================================

// A column of small numbers was summed up as nothing but zeros.
func TestStats_SmallAndLargeNumbersKeepTheirDigits(t *testing.T) {
	for number, want := range map[float64]string{
		0: "0", 25: "25", 2.5: "2.5", 1234.56789: "1234.5679", 100.0 / 3: "33.3333", -1.0 / 3: "-0.3333",
		0.00158114: "0.001581", 0.000025: "0.000025", -0.00004: "-0.00004",
		0.00000012341: "1.234e-07", 2e300: "2e+300", 1700000000000: "1700000000000",
	} {
		if got := formatStat(number); got != want {
			t.Errorf("formatStat(%g) = %s, want %s", number, got, want)
		}
	}

	figures := func(values ...string) map[string]string {
		found := map[string]string{}
		for _, row := range summarise(values, colTypeFloat).table {
			found[row[0]] = row[1]
		}
		return found
	}
	small := figures("0.000001", "0.000004", "0.000009", "0.00002")
	if small["Min"] != "0.000001" || small["Max"] != "0.00002" || small["Mean"] != "0.0000085" {
		t.Errorf("small numbers: min %s, max %s, mean %s", small["Min"], small["Max"], small["Mean"])
	}
	// What rounding leaves behind is not worth showing.
	if got := figures("0.1", "0.2", "-0.3"); got["Sum"] != "0" || got["Mean"] != "0" {
		t.Errorf("numbers that cancel out: sum %s, mean %s", got["Sum"], got["Mean"])
	}
	if got := figures("0.1", "0.1", "0.1"); got["Std Dev"] != "0" || got["Variance"] != "0" {
		t.Errorf("equal numbers: deviation %s, variance %s", got["Std Dev"], got["Variance"])
	}
}

// Each bar of a histogram has to say where it starts, which rounding to two
// decimals or cutting a long number short both prevented.
func TestStats_HistogramLabelsTellTheBarsApart(t *testing.T) {
	series := func(from, step float64, n int) (values []string) {
		for i := range n {
			values = append(values, strconv.FormatFloat(from+float64(i)*step, 'f', -1, 64))
		}
		return values
	}
	for name, values := range map[string][]string{
		"thousandths":  series(0.001, 0.0005, 30),
		"billionths":   series(0.000000001, 0.000000001, 30),
		"around one":   series(1, 1, 10),
		"across zero":  series(-0.11, 0.01, 23),
		"milliseconds": series(1700000000000, 86400000, 30),
		"enormous":     series(1e300, 1e299, 30),
		"many":         series(0, 1, 200),
	} {
		lines := strings.Split(strings.TrimRight(summarise(values, colTypeFloat).plot, "\n"), "\n")
		last := math.Inf(-1)
		for _, line := range lines {
			label, _, _ := strings.Cut(line, " ")
			start, err := strconv.ParseFloat(label, 64)
			if err != nil || start <= last || start == 0 && label[0] == '-' {
				t.Errorf("%s: a bar starts at %q after %g\n%s", name, label, last, strings.Join(lines, "\n"))
				break
			}
			last = start
			if cellWidth(line) > 38 {
				t.Errorf("%s: %q is wider than its pane", name, line)
			}
		}
		if len(lines) > maxPlottedValues {
			t.Errorf("%s: %d bars do not fit a standard terminal", name, len(lines))
		}
	}
}

// A standard terminal leaves the chart 38 cells. A longer line wrapped, and so
// did one with a line break in its value.
func TestStats_ChartKeepsToItsPane(t *testing.T) {
	values := []string{}
	for i := range 60_000 {
		values = append(values, []string{"Springfield-North", "Alice\nSmith", "大阪市中央区本町"}[i%3])
	}
	rows := [][]string{{"town", "ms"}}
	for i, value := range values {
		rows = append(rows, []string{value, strconv.Itoa(1700000000000 + i*86400000)})
	}
	for name, plot := range map[string]string{
		"text":    summarise(values, colTypeStr).plot,
		"numbers": summarise([]string{"1700000000000", "1700086400000", "1700172800000"}, colTypeFloat).plot,
	} {
		lines := strings.Split(strings.TrimRight(plot, "\n"), "\n")
		for _, line := range lines {
			if !strings.HasSuffix(line, "%)") || cellWidth(line) > 38 || cellWidth(line) != cellWidth(lines[0]) {
				t.Errorf("%s: %q is %d cells wide", name, line, cellWidth(line))
			}
		}
	}

	v := startTable(t, rows...)
	v.on(func() { v.screen.SetSize(80, 24) })
	v.press('i')
	if text := v.text(); strings.Count(text, "20000 (33%)│") != 3 {
		t.Errorf("the chart is broken up:\n%s", text)
	}
}

// 99/99/9999 often stands for a date nobody knows.
func TestDates_APlaceholderSettlesNothing(t *testing.T) {
	for _, placeholder := range []string{"99/99/9999", "31/31/2024", "TB/D /2024", "00/13/2024"} {
		rows := [][]string{{"d"}, {placeholder}}
		for range 20 {
			rows = append(rows, []string{"03/04/2024"})
		}
		if got := bufferWith(t, rows).autoDetectColumnType(0); got != colTypeDate {
			t.Errorf("%s makes the column %v, want %v", placeholder, got, colTypeDate)
		}
		if got := bufferWith(t, append(rows, []string{"25/12/2023"})).autoDetectColumnType(0); got != colTypeDayFirst {
			t.Errorf("after %s, a real date leaves the column %v, want %v", placeholder, got, colTypeDayFirst)
		}
	}
}

// Every line starts with nothing, so an empty prefix skipped them all.
func TestArgs_AnEmptySkipPrefixSkipsNothing(t *testing.T) {
	args := Args{SkipSymbol: []string{"#", "", "//"}}
	if got := args.intakeConfig().SkipPrefix; !reflect.DeepEqual(got, []string{"#", "//"}) {
		t.Errorf("the prefixes are %q", got)
	}
	if len(args.SkipSymbol) != 3 {
		t.Errorf("the arguments were changed to %q", args.SkipSymbol)
	}
}

// Many tab-separated files hold quotes that quote nothing. One that opened a
// field and never closed it took in the rest of the row.
func TestIntake_AStrayQuoteLeavesTheColumnsAlone(t *testing.T) {
	tests := []struct {
		name, text string
		want       [][]string
	}{
		{"a.tsv", "id\ttitle\tyear\n1\t\"Sunday Night\" Special\t1999\n2\t\"Heroes\t2000\n",
			[][]string{{"id", "title", "year"}, {"1", `"Sunday Night" Special`, "1999"}, {"2", `"Heroes`, "2000"}}},
		{"a.csv", "id,title,year\n1,\"Sunday\" x,1999\n",
			[][]string{{"id", "title", "year"}, {"1", `"Sunday" x`, "1999"}}},
		{"a.tsv", "id\ta\tb\n1\t5\" x\t\"y\" z\n",
			[][]string{{"id", "a", "b"}, {"1", `5" x`, `y" z`}}},
		// A row that quotes properly is short because it is short.
		{"a.csv", "a,b,c\n\"x,y\",1\n1,\"x,y\"\n5\" z,\"x,y\"\n",
			[][]string{{"a", "b", "c"}, {"x,y", "1", "NaN"}, {"1", "x,y", "NaN"}, {`5" z`, "x,y", "NaN"}}},
		// A file cut off within a quoted field has all its columns.
		{"a.csv", "a,b,c\n\"x,y\",1,\"cut, off",
			[][]string{{"a", "b", "c"}, {"x,y", "1", "cut, off"}}},
		{"a.csv", "a,b,c,d\n\"x,y\",1,\"cut, off",
			[][]string{{"a", "b", "c", "d"}, {"x,y", "1", "cut, off", "NaN"}}},
	}
	for _, tc := range tests {
		got, err := loadNamed(t, tc.name, tc.text, IntakeConfig{})
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q\n is %q, %v\nwant %q", tc.text, got, err, tc.want)
		}
	}

	// The same once the first rows are in.
	var text strings.Builder
	text.WriteString("id\ttitle\tyear\n")
	for range 5000 {
		text.WriteString("1\t\"Sunday Night\" Special\t1999\n")
	}
	rows, err := loadNamed(t, "a.tsv", text.String(), IntakeConfig{})
	if err != nil || len(rows) != 5001 {
		t.Fatalf("%d rows, %v", len(rows), err)
	}
	for i, row := range rows {
		if len(row) != 3 || i > 0 && row[2] != "1999" {
			t.Fatalf("row %d is %q", i, row)
		}
	}
}

// A list of decimals was split at the point, and one of dates at the hyphens.
func TestSepDetect_ALineThatIsOneValueIsOneColumn(t *testing.T) {
	for _, text := range []string{
		"price\n3.14\n2.71\n1.41\n", "3.14\n2.71\n", "day\n2024-01-02\nNA\n2024-01-03\n", "2024/01/02\n2024/01/03\n", "-1.5\n-2.5\n", "09:30:00\n10:45:00\n",
	} {
		want := [][]string{}
		for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			want = append(want, []string{line})
		}
		got, err := loadNamed(t, "list.txt", text, IntakeConfig{})
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q is %q, %v", text, got, err)
		}
	}
	// What has several values to a line still splits as it did.
	sd := sepDetecor{}
	for want, lines := range map[rune][]string{
		':': {"root:x:0", "daemon:x:1"}, ' ': {"1 2 3", "4 5 6"}, ',': {"1,234", "5,678"}, '.': {"a.b.c", "d.e.f"}, '-': {"x-1", "y-2"},
	} {
		if got := sd.sepDetect(lines); got != want {
			t.Errorf("sepDetect(%q) = %q, want %q", lines, got, want)
		}
	}
}

// selectionOnScreen is the text painted where the cursor is.
func (v *viewerUnderTest) selectionOnScreen() string {
	v.t.Helper()
	v.on(func() {}) // a repaint that no key asked for, as during a load
	var out strings.Builder
	v.on(func() {
		cells, _, _ := v.screen.GetContents()
		for _, c := range cells {
			if _, background, _ := c.Style.Decompose(); background == selectedCellBackColor {
				out.WriteString(string(c.Runes))
			}
		}
	})
	return strings.Trim(out.String(), " │")
}

// The table kept the cursor's column on screen only until the next repaint.
func TestTable_TheCursorStaysOnScreen(t *testing.T) {
	rows := [][]string{}
	for r := range 100 {
		row := []string{}
		for c := range 30 {
			row = append(row, fmt.Sprintf("r%dc%d%s", r, c, strings.Repeat("x", c%4*(5+r%7))))
		}
		rows = append(rows, row)
	}
	v := startTable(t, rows...)
	check := func(after string) {
		t.Helper()
		var want string
		v.on(func() { want, _ = view.Cell(view.Cursor()) })
		if got := v.selectionOnScreen(); got != want {
			t.Errorf("after %s the cursor shows %q, want %q", after, got, want)
		}
	}
	v.press('$')
	check("$")
	v.press('G')
	check("G")
	v.press('h', 'h')
	check("hh")
	v.press('S')
	check("S")
	for _, size := range [][2]int{{60, 12}, {45, 30}, {120, 8}} {
		v.on(func() { v.screen.SetSize(size[0], size[1]) })
		check(fmt.Sprint("resizing to ", size))
	}

	// A table that ends on screen is followed to its end when the window shrinks.
	short := [][]string{}
	for i := range 20 {
		short = append(short, []string{"row " + strconv.Itoa(i)})
	}
	v = startTable(t, short...)
	v.press('j', 'j')
	var text string
	v.on(func() {
		v.screen.SetSize(120, 10)
		app.ForceDraw() // a further paint would bring the cursor back
		text = v.painted()
	})
	if !strings.Contains(text, "row 2 ") {
		t.Errorf("shrinking the window of a short table loses the cursor:\n%s", text)
	}
}

// gg goes to the first row, as G goes to the last, and neither leaves the column.
func TestTable_GGStaysInItsColumn(t *testing.T) {
	rows := [][]string{{"a", "b"}}
	for i := range 100 {
		rows = append(rows, []string{strconv.Itoa(i), "row " + strconv.Itoa(i)})
	}
	v := startTable(t, rows...)
	v.press("lGgg")
	v.on(func() {
		if row, col := view.Cursor(); row != 0 || col != 1 {
			t.Errorf("the cursor is at %d,%d, want 0,1", row, col)
		}
	})
	if text := v.text(); !strings.Contains(text, "row 0 ") {
		t.Errorf("the first row is not on screen:\n%s", text)
	}
}

// Widths come from the first rows, so a running number was cut once it had more
// digits than those: 29999 read "299..." in a window with room to spare.
func TestTable_LaterValuesAreShownInFull(t *testing.T) {
	rows := [][]string{{"id", "name", "note", "end"}}
	for i := 1; i <= 20_000; i++ {
		rows = append(rows, []string{strconv.Itoa(i), "customer " + strconv.Itoa(i), "", "last"})
	}
	v := startTable(t, rows...)
	v.press("G")
	if text := v.text(); !strings.Contains(text, " 20000 │ customer 20000 │") || strings.Contains(text, "...") {
		t.Errorf("the last rows are cut:\n%s", text)
	}

	// A column that takes what is left over has to leave the room for that, and
	// one that turns out to be long takes a share from then on.
	long := strings.Repeat("long ", 30)
	for name, note := range map[string]func(i int) string{
		"long from the start": func(int) string { return long },
		"long later on":       func(i int) string { return long[:len(long)*(i/15_000)] },
	} {
		for i := range rows[1:] {
			rows[i+1][2] = note(i)
		}
		v := startTable(t, rows...)
		v.press("G")
		v.on(func() {}) // nothing may shift on the next repaint
		lines := strings.Split(v.text(), "\n")
		if !strings.Contains(lines[2], " │ last ") || !strings.Contains(lines[2], strings.Repeat("long ", 14)) {
			t.Errorf("%s: a row reads %q", name, lines[2])
		}
	}
}

// Where the window ended within a column of numbers, only their last digits
// were left: 123456789 read "89…".
func TestTable_TheWindowCutsTheEndOfANumber(t *testing.T) {
	rows := [][]string{{"n"}, {"1"}, {"2"}}
	for c := range 9 {
		rows[0] = append(rows[0], "amount"+strconv.Itoa(c))
		rows[1] = append(rows[1], "123456789")
		rows[2] = append(rows[2], "7")
	}
	v := startTable(t, rows...)
	for width := 76; width <= 100; width++ {
		v.on(func() { v.screen.SetSize(width, 12) })
		v.on(func() {})
		lines := strings.Split(v.text(), "\n")
		for i, want := range map[int]string{0: "amount", 1: "123456789"} {
			cells := strings.Split(strings.TrimRight(lines[i], " "), "│")
			last := strings.TrimSpace(cells[len(cells)-1])
			if start, cut := strings.CutSuffix(last, "…"); cut && !strings.HasPrefix(want, strings.TrimSpace(start)) && !strings.HasPrefix(start, want) {
				t.Errorf("%d cells wide: %q is cut to %q", width, want, last)
			}
		}
	}

	// With room for all of it, it lines up on the right as the others do, and it
	// is not cut for want of the blank after it.
	v = startTable(t, []string{"n", "amount", "total"}, []string{"1", "12", "123456789"}, []string{"2", "345", "7"})
	for width := 23; width <= 40; width++ {
		v.on(func() { v.screen.SetSize(width, 12) })
		v.on(func() {})
		lines := strings.Split(v.text(), "\n")
		if !strings.Contains(lines[1], "│ 123456789") || width > 23 && !strings.Contains(lines[2], "│         7") {
			t.Errorf("%d cells wide: the last column reads %q, %q", width, lines[1], lines[2])
		}
	}
}

// In a narrow window a long first column left no room for any other, so the
// cursor went where nobody could see it.
func TestTable_AFrozenColumnLeavesRoomForTheCursor(t *testing.T) {
	v := startTable(t, []string{"title", "n"}, []string{strings.Repeat("long ", 20), "12345"}, []string{"short", "67890"})
	v.on(func() { v.screen.SetSize(45, 12) })
	v.press('j', 'l')
	if got := v.selectionOnScreen(); got != "12345" {
		t.Errorf("the cursor shows %q, want 12345", got)
	}
	v.press('h')
	if got := v.selectionOnScreen(); !strings.HasPrefix(got, "long long") {
		t.Errorf("back on the first column the cursor shows %q", got)
	}
	// With room for both, the first column stays in place.
	v.on(func() { v.screen.SetSize(100, 12) })
	v.press('l')
	if got, text := v.selectionOnScreen(), v.text(); got != "12345" || !strings.Contains(text, "long long") {
		t.Errorf("the cursor shows %q in\n%s", got, text)
	}
}
