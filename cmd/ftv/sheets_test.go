package main

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

const testWorkbook = "../../data/test/workbook.xlsx"

func TestFindSheet(t *testing.T) {
	list := []*sheet{{name: "Notes", hidden: true}, {name: "Q1"}, {name: "2"}, {name: "Last"}}
	for want, index := range map[string]int{"": 1, "q1": 1, "2": 2, "1": 0, "4": 3, "notes": 0} {
		if got, err := findSheet(list, want); err != nil || got != index {
			t.Errorf("findSheet(%q) = %d, %v, want %d", want, got, err, index)
		}
	}
	for _, want := range []string{"0", "5", "-1", "Q9"} {
		_, err := findSheet(list, want)
		if err == nil || !strings.Contains(err.Error(), "Notes, Q1, 2, Last") {
			t.Errorf("findSheet(%q) error = %v, want one listing the sheets", want, err)
		}
	}
	if got, err := findSheet([]*sheet{{name: "A", hidden: true}}, ""); err != nil || got != 0 {
		t.Errorf("with every sheet hidden got %d, %v, want the first", got, err)
	}
}

func TestSheetSet_StepSkipsHiddenAndWraps(t *testing.T) {
	set := &sheetSet{list: []*sheet{{name: "a"}, {name: "b", hidden: true}, {name: "c"}}}
	for _, tt := range []struct{ from, delta, want int }{{0, 1, 2}, {2, 1, 0}, {0, -1, 2}, {1, 1, 2}, {1, -1, 0}} {
		set.current = tt.from
		if got := set.step(tt.delta); got != tt.want {
			t.Errorf("step(%d) from %d = %d, want %d", tt.delta, tt.from, got, tt.want)
		}
	}
	single := &sheetSet{list: []*sheet{{name: "a"}}}
	if got := single.step(1); got != 0 {
		t.Errorf("step in a single sheet = %d, want 0", got)
	}
}

func TestOpenInput(t *testing.T) {
	set, err := openInput(testWorkbook, "q2")
	if err != nil {
		t.Fatal(err)
	}
	if len(set.list) != 5 || set.active().name != "Q2" {
		t.Errorf("got %d sheets starting on %q", len(set.list), set.active().name)
	}

	set, err = openInput("../../data/test/test.csv", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(set.list) != 1 {
		t.Errorf("a text file gave %d sheets, want 1", len(set.list))
	}
	if src, err := set.active().open(); err != nil {
		t.Error(err)
	} else {
		_ = src.Close()
	}

	if _, err := openInput("../../data/test/test.csv", "Q1"); err == nil || !strings.Contains(err.Error(), "--sheet") {
		t.Errorf("--sheet on a text file: error = %v", err)
	}
}

// viewerUnderTest runs the real event loop on a simulated screen.
type viewerUnderTest struct {
	t       *testing.T
	screen  tcell.SimulationScreen
	stopped chan struct{} // closed when the event loop ends
}

func startViewer(t *testing.T, set *sheetSet) *viewerUnderTest {
	t.Helper()
	initView()
	args.setDefault()
	args.FileName = "book.xlsx"
	sheets = set

	start := sheets.active()
	intake, err := start.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if err := intake.Into(start.view.BeginLoad()); err != nil {
		t.Fatal(err)
	}
	start.progress.Finish()
	start.view.EndLoad()
	view = start.view
	if err := drawUI(); err != nil {
		t.Fatal(err)
	}
	return runOnScreen(t)
}

// startViewerWhileLoading comes up with the starting sheet still loading, along
// the path main takes. The sheet needs intakeDetectLines rows ready.
func startViewerWhileLoading(t *testing.T, set *sheetSet) *viewerUnderTest {
	t.Helper()
	wasDebug := debug
	debug = true // leaves running the event loop, and exiting, to the test
	t.Cleanup(func() { debug = wasDebug })
	initView()
	args.setDefault()
	args.FileName = "book.xlsx"
	sheets = set

	start := sheets.active()
	intake, err := start.prepare()
	if err != nil {
		t.Fatal(err)
	}
	view = start.view
	loadProgressively(start, intake, false)
	return runOnScreen(t)
}

func runOnScreen(t *testing.T) *viewerUnderTest {
	t.Helper()
	screen := tcell.NewSimulationScreen("UTF-8")
	app.SetScreen(screen) // initialises it, which also resets its size
	screen.SetSize(120, 30)
	v := &viewerUnderTest{t: t, screen: screen, stopped: make(chan struct{})}
	running := app
	go func() {
		defer close(v.stopped)
		if err := running.SetRoot(UI, true).SetFocus(UI).Run(); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() {
		running.Stop()
		<-v.stopped
	})
	return v
}

// on runs f on the event loop, where the view may be read.
func (v *viewerUnderTest) on(f func()) {
	v.t.Helper()
	done := make(chan struct{})
	go func() { app.QueueUpdateDraw(f); close(done) }()
	select {
	case <-done:
	case <-v.stopped:
		v.t.Fatal("the viewer has closed")
	}
}

// press sends keys as the event loop does, from the root down, so that a dialog
// sees them before its fields do. A string is typed a character at a time.
func (v *viewerUnderTest) press(keys ...any) {
	v.t.Helper()
	send := func(key tcell.Key, r rune) {
		v.on(func() {
			UI.InputHandler()(tcell.NewEventKey(key, r, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
		})
	}
	for _, key := range keys {
		switch k := key.(type) {
		case rune:
			send(tcell.KeyRune, k)
		case string:
			for _, r := range k {
				send(tcell.KeyRune, r)
			}
		case tcell.Key:
			send(k, 0)
		default:
			v.t.Fatalf("press cannot send %T", key)
		}
	}
}

// column is what the table shows in one screen column, without the header.
func (v *viewerUnderTest) column(col int) (values []string) {
	v.t.Helper()
	v.on(func() { values = shownColumn(col) })
	return values
}

// shownColumn is column for a function that is already on the event loop.
func shownColumn(col int) []string {
	values := []string{}
	first, _ := view.Freeze()
	for row := first; row < visibleRows(); row++ {
		value, _ := view.Cell(row, col)
		values = append(values, value)
	}
	return values
}

// waitFor polls a condition on the event loop.
func (v *viewerUnderTest) waitFor(what string, ok func() bool) {
	v.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		done := false
		v.on(func() { done = ok() })
		if done {
			return
		}
	}
	v.t.Fatalf("timed out waiting for %s\n%s", what, v.text())
}

func (v *viewerUnderTest) waitLoaded(name string) {
	v.t.Helper()
	v.waitFor(name+" to load", func() bool {
		_, _, _, complete := sheets.active().progress.Snapshot()
		return sheets.active().name == name && complete && !view.Loading()
	})
}

// text returns what is painted, after painting it.
func (v *viewerUnderTest) text() (text string) {
	v.t.Helper()
	v.on(func() {}) // repaint first
	v.on(func() { text = v.painted() })
	return text
}

// painted is text for a function that is already on the event loop.
func (v *viewerUnderTest) painted() string {
	var out strings.Builder
	cells, width, _ := v.screen.GetContents()
	for i, c := range cells {
		if i > 0 && i%width == 0 {
			out.WriteByte('\n')
		}
		out.WriteString(string(c.Runes))
	}
	return out.String()
}

func openTestWorkbook(t *testing.T, sheet string) *sheetSet {
	t.Helper()
	set, err := openInput(testWorkbook, sheet)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func TestSheets_KeepTheirStateAcrossSwitches(t *testing.T) {
	v := startViewer(t, openTestWorkbook(t, ""))

	v.press('l', 'S', 'x') // sort by Sales, largest first, then hide it
	v.on(func() {
		applyFilter(t, view, 0, FilterOptions{Query: "t", Operator: opContains})
		searchFor(t, view, MatchSpec{Query: "East", Operator: opContains})
		bufferTable.Select(2, 1)
	})
	type state struct {
		cells            [][]string
		columns          []int
		filters, matches int
		row, col, loaded int
	}
	snapshot := func() (s state) {
		v.on(func() {
			for col := range visibleCols() {
				s.cells = append(s.cells, shownColumn(col))
			}
			s.columns = shownFileColumns(view)
			s.filters, s.matches = view.FilterCount(), view.MatchCount()
			s.row, s.col = bufferTable.GetSelection()
			s.loaded, _ = view.table.dims()
		})
		return s
	}
	before := snapshot()
	if before.filters != 1 || before.matches != 1 || !reflect.DeepEqual(before.columns, []int{0, 2}) {
		t.Fatalf("setup did not take: %+v", before)
	}

	v.press(tcell.KeyTab)
	v.waitLoaded("Q1")
	q1 := snapshot()
	if q1.filters != 0 || q1.matches != 0 || q1.row != 0 || q1.col != 0 || len(q1.columns) != 2 || q1.loaded != 4 {
		t.Errorf("Q1 inherited state from Summary: %+v", q1)
	}
	if text := v.text(); !strings.Contains(text, "Pen") || !strings.Contains(text, "[Q1]") || !strings.Contains(text, "2/4") {
		t.Errorf("Q1 is not on screen:\n%s", text)
	}

	v.press(tcell.KeyBacktab)
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Errorf("Summary changed across the switch:\nbefore %+v\nafter  %+v", before, after)
	}
}

func TestSheets_PickerOpensHiddenSheets(t *testing.T) {
	v := startViewer(t, openTestWorkbook(t, ""))
	v.press('o')
	if text := v.text(); !strings.Contains(text, "Lookup (hidden)") {
		t.Fatalf("the list does not mark the hidden sheet:\n%s", text)
	}
	v.press('j', 'j', 'j', tcell.KeyEnter)
	v.waitLoaded("Lookup")
	v.on(func() {
		if app.GetFocus() != bufferTable {
			t.Error("focus did not return to the table")
		}
	})
	v.press('o', 'k', tcell.KeyEscape)
	v.waitLoaded("Lookup")
}

// getCol panics on column -1, which is where the cursor is on an empty sheet.
func TestSheets_EmptySheetIgnoresTableKeys(t *testing.T) {
	v := startViewer(t, openTestWorkbook(t, "Empty"))
	if text := v.text(); !strings.Contains(text, "This sheet is empty") {
		t.Errorf("an empty sheet does not say so:\n%s", text)
	}
	for _, r := range "hjklggG0$wb/nNfrsSitWcx" {
		v.press(r)
	}
	v.press(tcell.KeyEnter, tcell.KeyCtrlD, tcell.KeyCtrlU, tcell.KeyDown, tcell.KeyEnd, tcell.KeyEscape)
	v.on(func() {
		if app.GetFocus() != bufferTable {
			t.Error("a key opened a dialog over an empty sheet")
		}
	})
	v.press(tcell.KeyTab)
	v.waitLoaded("Summary")
}

func TestSheets_SingleSheetHasNoStripOrSwitching(t *testing.T) {
	set, err := openInput("../../data/test/test.csv", "")
	if err != nil {
		t.Fatal(err)
	}
	v := startViewer(t, set)
	before := v.text()
	v.press(tcell.KeyTab, tcell.KeyBacktab, 'o')
	if after := v.text(); after != before {
		t.Errorf("sheet keys changed a text file's screen:\n%s", after)
	}
	if strings.Contains(before, "1/1") {
		t.Errorf("a text file shows a sheet strip:\n%s", before)
	}
}

// slowSheet yields rows only as the test releases them, then ends with err.
func slowSheet(name string, release <-chan []string, end error) *sheet {
	return &sheet{name: name, open: func() (Source, error) {
		return Source{Size: 1000, Cells: func() ([]string, int64, error) {
			row, ok := <-release
			if !ok {
				return nil, 0, end
			}
			return row, 1, nil
		}}, nil
	}}
}

func fixedSheet(name string, rows ...[]string) *sheet {
	return &sheet{name: name, open: func() (Source, error) { return cellsSource(rows...), nil }}
}

func TestSheets_BackgroundLoadLeavesTheScreenAlone(t *testing.T) {
	release := make(chan []string)
	v := startViewer(t, &sheetSet{list: []*sheet{
		fixedSheet("First", []string{"a"}, []string{"1"}, []string{"2"}),
		slowSheet("Slow", release, io.EOF),
	}})
	v.press('j')
	v.press(tcell.KeyTab)
	v.waitFor("the loading readout", func() bool { return sheets.current == 1 && strings.Contains(footerSays(200), "%") })
	v.press('i', 's', tcell.KeyEnter) // nothing has arrived, so there is nothing to act on

	v.press(tcell.KeyTab)
	before := v.text()
	for _, value := range []string{"late", "x", "y"} {
		release <- []string{value}
	}
	close(release)
	slow := sheets.list[1]
	v.waitFor("the background load", func() bool { _, _, _, complete := slow.progress.Snapshot(); return complete })
	time.Sleep(3 * progressRefreshInterval)
	if after := v.text(); after != before {
		t.Errorf("a background load changed the screen:\n%s\n--- became ---\n%s", before, after)
	}

	v.press(tcell.KeyTab)
	if text := v.text(); !strings.Contains(text, "late") || !strings.Contains(text, "Loaded 3 rows") {
		t.Errorf("the finished sheet is not shown:\n%s", text)
	}
}

func TestSheets_FailedLoadReturnsAndCanBeRetried(t *testing.T) {
	attempts := 0
	broken := &sheet{name: "Broken", open: func() (Source, error) {
		attempts++
		if attempts == 1 {
			rows := make(chan []string)
			close(rows)
			return slowSheet("", rows, errors.New("cell B7: damaged")).open()
		}
		return cellsSource([]string{"ok"}, []string{"1"}), nil
	}}
	v := startViewer(t, &sheetSet{list: []*sheet{fixedSheet("Good", []string{"a"}, []string{"1"}, []string{"2"}), broken}})
	v.press('j', tcell.KeyTab)
	v.waitFor("the error", func() bool { return strings.Contains(v.painted(), "damaged") })
	v.on(func() {
		if row, _ := bufferTable.GetSelection(); sheets.current != 0 || view != sheets.list[0].view || row != 1 {
			t.Errorf("not back where we were: sheet %d row %d", sheets.current, row)
		}
	})
	v.press(tcell.KeyTab)
	v.waitLoaded("Broken")
	if text := v.text(); !strings.Contains(text, "ok") {
		t.Errorf("the retry is not shown:\n%s", text)
	}
}

func TestSheets_UnreadableSheetReportsAndStays(t *testing.T) {
	missing := &sheet{name: "Gone", open: func() (Source, error) { return Source{}, errors.New("sheet Gone: missing") }}
	v := startViewer(t, &sheetSet{list: []*sheet{fixedSheet("Good", []string{"a"}, []string{"1"}), missing}})
	v.press(tcell.KeyTab)
	v.waitFor("the error", func() bool { return sheets.current == 0 && strings.Contains(v.painted(), "missing") })
}

func TestSheetStrip_AlwaysShowsTheCurrentSheet(t *testing.T) {
	set := &sheetSet{}
	for _, name := range []string{"January", "February", "[red]March", "April", "Q[1]", "A very long sheet name indeed", "六月", "July"} {
		set.list = append(set.list, &sheet{name: name})
	}
	set.list = append(set.list, &sheet{name: "Secret", hidden: true})
	for current, s := range set.list {
		set.current = current
		for _, width := range []int{0, 12, 20, 40, 60, 200} {
			names, count := sheetStrip(set, width)
			if used := tview.TaggedStringWidth(names) + tview.TaggedStringWidth(count); used > max(width, len(count)) {
				t.Errorf("sheet %q at width %d takes %d cells: %q", s.name, width, used, names)
			}
			// A narrow terminal may cut the name short, but never drop it.
			want := "[" + s.name[:1]
			if width >= 60 {
				want = "[" + s.name + "]"
			}
			painted := tview.NewTextView().SetDynamicColors(true).SetText(names).GetText(true)
			if s.name[0] < 0x80 && width >= 20 && !strings.Contains(painted, want) {
				t.Errorf("sheet %q is missing at width %d: %q", s.name, width, names)
			}
			if hidden := strings.Contains(names, "Secret"); hidden != (s.name == "Secret") && width == 200 {
				t.Errorf("hidden sheet shown = %v while on %q", hidden, s.name)
			}
		}
	}
}

func TestTableShowsLineBreaksAsSpaces(t *testing.T) {
	v := startViewer(t, openTestWorkbook(t, "Q2"))
	if text := v.text(); !strings.Contains(text, "restocked in May") {
		t.Errorf("a line break broke the row:\n%s", text)
	}
	v.press('j', tcell.KeyEnter)
	v.on(func() {
		if text := app.GetFocus().(*tview.TextView).GetText(true); !strings.Contains(text, "restocked\nin May") {
			t.Errorf("the row viewer lost the line break: %q", text)
		}
	})
}

// Only the bracket before the current sheet's name was in its colour: the tag
// that keeps the bracket literal also ended it.
func TestSheetStrip_CurrentNameHasItsColour(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	names, _ := sheetStrip(&sheetSet{list: []*sheet{{name: "One"}, {name: "Two"}}, current: 1}, 60)
	tview.Print(screen, names, 0, 0, 60, tview.AlignLeft, footerCentreColor)
	for x, want := range "One   [Two]" {
		got, _, style, _ := screen.GetContent(x, 0)
		colour, _, attrs := style.Decompose()
		current := x >= 6
		if got != want || (colour == footerLeftColor) != current || (attrs&tcell.AttrBold != 0) != current {
			t.Errorf("cell %d is %q, %v, attributes %v", x, got, colour, attrs)
		}
	}
}
