package main

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// footerSays is the text of the footer for the sheet on screen.
func footerSays(width int) string {
	text := foot.layout(sheets.active(), width, time.Now())
	return text.left + "|" + text.centre + "|" + text.right
}

// footerOver sets up a view of people.csv, three rows by two columns, for the
// footer to describe.
func footerOver(t *testing.T) *sheet {
	t.Helper()
	initView()
	args.setDefault()
	args.FileName = "data/people.csv"
	view = viewOf(t, []string{"name", "age"}, []string{"Ann", "31"}, []string{"Bob", "25"}, []string{"Cleo", "47"})
	s := sheets.active()
	s.view = view
	s.progress.Set(4, 40, 100)
	s.progress.Finish()
	return s
}

func TestFooter_SparesTheLeastUsefulFirst(t *testing.T) {
	s := footerOver(t)
	foot.say("Filtered: 1 rows match")
	applyFilter(t, view, 0, FilterOptions{Query: "ann"})

	for _, tt := range []struct {
		width               int
		left, centre, right string
	}{
		{120, "people.csv  1 of 3×2  ·  0 hidden  ·  c columns  ·  ? help", "Filtered: 1 rows match", "name · Str   header  c1/2  "},
		{105, "people.csv  1 of 3×2  ·  0 hidden", "Filtered: 1 rows match", "name · Str   header  c1/2  "},
		{80, "people.csv  1 of 3×2", "Filtered: 1 rows match", "name · Str   header  c1/2  "},
		{70, "people.csv  1 of 3×2", "Filtered: 1 rows match", "header  c1/2  "},
		{47, "people.csv  1 of 3×2", "Filtered: 1 rows match", ""},
		{30, "", "Filtered: 1 rows match", ""},
		{12, "", "Filtered: 1…", ""},
	} {
		got := foot.layout(s, tt.width, time.Now())
		if got.left != tt.left || got.centre != tt.centre || got.right != tt.right {
			t.Errorf("at %d columns: %q, %q, %q\nwant %q, %q, %q", tt.width, got.left, got.centre, got.right, tt.left, tt.centre, tt.right)
		}
	}
}

// At no width may one part cover another.
func TestFooter_PartsNeverOverlap(t *testing.T) {
	s := footerOver(t)
	for _, message := range []string{"", "Found 3 matches (1/3)", "Current column has no filter - navigate to filtered column to remove", "列の幅 [red] 制限"} {
		foot.say("%s", message)
		for width := 1; width <= 200; width++ {
			text := foot.layout(s, width, time.Now())
			line := text.line(width)
			if got := tview.TaggedStringWidth(line); got > width {
				t.Fatalf("%q at %d columns takes %d", message, width, got)
			}
			if spare := width - cellWidth(text.left) - cellWidth(text.centre) - cellWidth(text.right); text.left != "" && spare < footerGap {
				t.Fatalf("%q at %d columns runs into the file name", message, width)
			}
			if text.centre == "" {
				t.Fatalf("%q at %d columns says nothing", message, width)
			}
		}
	}
}

func TestFooter_LongMessageIsCutBeforeTheCursorGoes(t *testing.T) {
	s := footerOver(t)
	foot.say("Current column has no filter - navigate to filtered column to remove")
	got := foot.layout(s, 80, time.Now())
	if got.right != "header  c1/2  " || !strings.HasPrefix(got.centre, "Current column has no filter") || !strings.HasSuffix(got.centre, "…") {
		t.Errorf("at 80 columns: %+v", got)
	}
}

func TestFooter_MessageDuringALoad(t *testing.T) {
	s := footerOver(t)
	view.BeginLoad()
	s.progress = &LoadProgress{}
	s.progress.Set(4, 40, 100)
	now := time.Now()

	if got := foot.layout(s, 120, now).centre; !strings.Contains(got, "40.0%  4 rows") || !strings.Contains(got, "█") {
		t.Errorf("with nothing said the footer shows %q", got)
	}
	if got := foot.layout(s, 75, now).centre; got != "40.0%  4 rows" {
		t.Errorf("short of space the progress is %q, want it without the bar", got)
	}
	foot.say("Sorted")
	if got := foot.layout(s, 120, now.Add(messageTime-time.Second)).centre; got != "Sorted" {
		t.Errorf("within %v the footer shows %q", messageTime, got)
	}
	if got := foot.layout(s, 120, now.Add(messageTime+time.Second)).centre; !strings.Contains(got, "40.0%") {
		t.Errorf("after %v the footer shows %q", messageTime, got)
	}
	foot.userActed()
	if got := foot.layout(s, 120, now).centre; !strings.Contains(got, "40.0%") {
		t.Errorf("after a key the footer shows %q", got)
	}

	// Once loaded, a message stays until the next.
	s.progress.Finish()
	view.EndLoad()
	foot.say("Sorted")
	foot.userActed()
	if got := foot.layout(s, 120, now.Add(time.Hour)).centre; got != "Sorted" {
		t.Errorf("an hour after the load the footer shows %q", got)
	}
}

func TestFooter_NoticeStaysUntilTheUserActs(t *testing.T) {
	s := footerOver(t)
	foot.showNotice("cell [A9] is damaged: " + strings.Repeat("long words ", 40))
	foot.say("Sorted")
	text := foot.layout(s, 60, time.Now().Add(time.Hour))
	if len(text.notice) != noticeMaxLines || text.left != "" || text.centre != "" {
		t.Errorf("a notice shares the footer: %+v", text)
	}
	for _, line := range text.notice {
		if got := tview.TaggedStringWidth(line); got > 60 {
			t.Errorf("a line of %d cells in 60: %q", got, line)
		}
	}
	foot.userActed()
	if text := foot.layout(s, 60, time.Now()); text.notice != nil || text.centre != "Sorted" {
		t.Errorf("after a key: %+v", text)
	}
}

func TestFooter_FilterLineFitsTheWidth(t *testing.T) {
	s := footerOver(t)
	if got := foot.layout(s, 120, time.Now()).filters; got != "" {
		t.Errorf("with no filter there is a line %q", got)
	}
	applyFilter(t, view, 0, FilterOptions{Query: "ann", Operator: opContains})
	for _, tt := range []struct {
		width, col int
		want       string
	}{
		{120, 0, `🔎 Filter Active: [name] contains "ann"  |  1 filters total  |  Press 'r' to remove this filter`},
		{80, 0, `🔎 Filter Active: [name] contains "ann"  |  1 filters total`},
		{45, 0, `🔎 Filter Active: [name] contains "ann"`},
		{20, 0, `🔎 Filter Active: […`},
		{120, 1, `🔎 1 filters active  |  Navigate to filtered column and press 'r' to remove`},
		{40, 1, `🔎 1 filters active`},
	} {
		view.SetCursor(0, tt.col)
		if got := foot.layout(s, tt.width, time.Now()).filters; got != tt.want {
			t.Errorf("at %d columns, on column %d: %q, want %q", tt.width, tt.col, got, tt.want)
		}
	}
}

// A bracket in a name must neither start a tag nor end the colour.
func TestFooter_BracketsKeepTheirColour(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	const name = "a[red]b[c"
	tview.Print(screen, paint(name, footerRightColor), 0, 0, 40, tview.AlignLeft, footerLeftColor)
	for x, want := range name {
		got, _, style, _ := screen.GetContent(x, 0)
		if colour, _, _ := style.Decompose(); got != want || colour != footerRightColor {
			t.Errorf("cell %d is %q in %v, want %q in %v", x, got, colour, want, footerRightColor)
		}
	}
}

// A source with a known size gets a determinate bar; one without gets a
// spinner, because no honest percentage exists for a stream or a .gz.
func TestLoadingStatus(t *testing.T) {
	determinate, _ := loadingStatus(1500, 50, 200, 0)
	if !strings.Contains(determinate, "█") {
		t.Errorf("determinate status %q should contain a bar", determinate)
	}
	if !strings.Contains(determinate, "25.0%") {
		t.Errorf("determinate status %q should report 25.0%%", determinate)
	}
	if !strings.Contains(determinate, "1,500 rows") {
		t.Errorf("determinate status %q should report a separated row count", determinate)
	}

	indeterminate, _ := loadingStatus(42, 0, 0, 0)
	if strings.Contains(indeterminate, "█") || strings.Contains(indeterminate, "%") {
		t.Errorf("indeterminate status %q should show neither bar nor percentage", indeterminate)
	}
	if !strings.ContainsRune(indeterminate, spinnerFrames[0]) {
		t.Errorf("indeterminate status %q should show a spinner frame", indeterminate)
	}
	if !strings.Contains(indeterminate, "42 rows") {
		t.Errorf("indeterminate status %q should report the row tally", indeterminate)
	}
}

// Bytes beyond the reported total must not produce a bar wider than its width
// or a percentage above 100.
func TestLoadingStatus_ClampsOvershoot(t *testing.T) {
	got, _ := loadingStatus(10, 500, 100, 0)
	if !strings.Contains(got, "100.0%") {
		t.Errorf("status %q should clamp to 100.0%%", got)
	}
	if strings.Count(got, "█") != progressBarWidth {
		t.Errorf("status %q should fill exactly %d cells", got, progressBarWidth)
	}
}

func TestLoadingStatus_SpinnerAdvances(t *testing.T) {
	seen := map[rune]bool{}
	for tick := 0; tick < spinnerTicksPerFrame*len(spinnerFrames); tick++ {
		spinner, _ := loadingStatus(1, 0, 0, tick)
		for _, r := range spinner {
			if r >= '⠀' && r <= '⣿' {
				seen[r] = true
			}
		}
	}
	if len(seen) != len(spinnerFrames) {
		t.Errorf("saw %d distinct spinner frames over one cycle, want %d", len(seen), len(spinnerFrames))
	}
}
