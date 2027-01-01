package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

var (
	footerLeftColor   = tcell.NewRGBColor(255, 150, 50)
	footerCentreColor = tcell.NewRGBColor(100, 200, 255)
	footerRightColor  = tcell.NewRGBColor(150, 255, 150)
	filterStripColor  = tcell.NewRGBColor(255, 140, 0)
)

const (
	// progressBarWidth is the cell width of the determinate loading bar.
	progressBarWidth = 22

	// spinnerTicksPerFrame slows the indeterminate spinner down from the
	// refresh rate to something readable.
	spinnerTicksPerFrame = 4

	// noticeMaxLines keeps a long notice from crowding out the table.
	noticeMaxLines = 3

	// messageTime is how long a message holds back the progress of a load.
	messageTime = 3 * time.Second

	// footerGap is the least space between the parts of the footer, and
	// minMessageWidth the least of a message worth showing beside them.
	footerGap       = 2
	minMessageWidth = 24
)

// waitingForColumns is said while every column asked for is still to come.
const waitingForColumns = "Waiting for selected columns"

// spinnerFrames animates the indeterminate case, where no total is knowable.
var spinnerFrames = []rune{'⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'}

// footer is the writing around the table: the filter line above it, and below
// it the file, a message and the cursor. Callers only say what happened. All
// else is worked out from the sheet on screen each time it is painted, so none
// of it can go stale, and for the width there is, so the parts never overlap.
type footer struct {
	message string
	until   time.Time // when a message said during a load gives way; zero otherwise
	notice  string
}

// say reports what the last action did. The message stays until the next one,
// except that during a load it gives way to the progress after messageTime or
// at the next key. Saying nothing brings back the state of the sheet.
func (f *footer) say(format string, a ...any) {
	f.message, f.until = fmt.Sprintf(format, a...), time.Time{}
	if view.Loading() {
		f.until = time.Now().Add(messageTime)
	}
}

// showNotice gives the whole footer to an error that must be read. It stays
// until the user acts, whatever is said meanwhile.
func (f *footer) showNotice(text string) { f.notice = text }

// userActed is told of every key and click, before what it does.
func (f *footer) userActed() {
	f.notice = ""
	if !f.until.IsZero() {
		f.message, f.until = "", time.Time{}
	}
}

// footerText is what to paint, each part fitting beside the others.
type footerText struct {
	filters             string   // the line above the table, if any
	notice              []string // as markup, in place of the rest, if any
	left, centre, right string
}

// layout works out the text for a sheet at a width and a time.
func (f *footer) layout(s *sheet, width int, now time.Time) footerText {
	text := footerText{}
	if f.notice != "" {
		text.notice = tview.WordWrap(escapeMarkup(f.notice), width)
		text.notice = text.notice[:min(len(text.notice), noticeMaxLines)]
	} else {
		text = f.fit(s, width, now)
	}
	text.filters = filterLine(s.view, width)
	return text
}

// fit chooses how much of each part there is room for.
func (f *footer) fit(s *sheet, width int, now time.Time) footerText {
	centre, shortCentre := f.message, f.message
	if centre == "" || !f.until.IsZero() && now.After(f.until) {
		centre, shortCentre = s.status(now)
	}
	file, hidden := fileInfo(s.view)
	right, shortRight := cursorInfo(s.view)
	const hints = "  ·  c columns  ·  ? help"

	// What can be spared, the least useful first.
	for _, text := range []footerText{
		{left: file + hidden + hints, centre: centre, right: right},
		{left: file + hidden, centre: centre, right: right},
		{left: file, centre: centre, right: right},
		{left: file, centre: shortCentre, right: right},
		{left: file, centre: shortCentre, right: shortRight},
	} {
		if text.room(width) >= cellWidth(text.centre) {
			return text
		}
	}
	for _, text := range []footerText{
		{left: file, centre: shortCentre, right: shortRight},
		{left: file, centre: shortCentre},
	} {
		if room := text.room(width); room >= minMessageWidth {
			text.centre = cutToWidth(shortCentre, room)
			return text
		}
	}
	return footerText{centre: cutToWidth(shortCentre, width)}
}

// room is how many cells are left for the centre.
func (t footerText) room(width int) int {
	for _, side := range []string{t.left, t.right} {
		if side != "" {
			width -= cellWidth(side) + footerGap
		}
	}
	return width
}

// line sets the three parts out in one line with the centre in the middle, or
// as near to it as the sides allow.
func (t footerText) line(width int) string {
	left, centre, right := cellWidth(t.left), cellWidth(t.centre), cellWidth(t.right)
	at := max(min((width-centre)/2, width-right-footerGap-centre), left+footerGap)
	if t.left == "" {
		at = max((width-centre)/2, 0)
	}
	return paint(t.left, footerLeftColor) + strings.Repeat(" ", at-left) +
		paint(t.centre, footerCentreColor) + strings.Repeat(" ", max(width-at-centre-right, 0)) +
		paint(t.right, footerRightColor)
}

// paint colours text, whatever it holds. The tag that keeps a bracket from
// starting one of the text's own is the colour again, so that it carries on.
func paint(text string, color tcell.Color) string {
	tag := fmt.Sprintf("[#%06x]", color.Hex())
	return tag + strings.ReplaceAll(text, "[", "["+tag) + "[-]"
}

// cellWidth returns how many cells of the screen text takes, which for Chinese,
// Japanese and Korean characters is two each.
func cellWidth(text string) int {
	for i := 0; i < len(text); i++ {
		if text[i] < ' ' || text[i] >= utf8.RuneSelf {
			return tview.TaggedStringWidth(escapeMarkup(text))
		}
	}
	return len(text)
}

func cutToWidth(text string, width int) string {
	if cellWidth(text) <= width {
		return text
	}
	cut := []rune(text)
	for len(cut) > 0 && cellWidth(string(cut))+1 > width {
		cut = cut[:len(cut)-1]
	}
	return string(cut) + "…"
}

// fileInfo names the file and its shape, and how many columns are not shown.
func fileInfo(v *ViewState) (file, hidden string) {
	_, cols := v.Dims()
	rows := formatCount(v.TotalRows())
	if v.Filtered() {
		rows = formatCount(v.DataRows()) + " of " + rows
	}
	return fmt.Sprintf("%s  %s×%d", filepath.Base(args.FileName), rows, cols),
		fmt.Sprintf("  ·  %d hidden", v.HiddenColumns())
}

// cursorInfo names where the cursor is and what it is on, and where alone.
func cursorInfo(v *ViewState) (full, short string) {
	rows, cols := v.Dims()
	row, col := v.Cursor()
	switch {
	case rows == 0:
		return "", "" // an empty sheet, or one whose rows are still to come
	case cols == 0:
		return waitingForColumns, ""
	}

	// Report the position within the data, counting from one.
	header, _ := v.Freeze()
	where := fmt.Sprintf("r%s/%s  c%d/%d  ", formatCount(row-header+1), formatCount(rows-header), col+1, cols)
	if row < header {
		where = fmt.Sprintf("header  c%d/%d  ", col+1, cols)
	}
	return fmt.Sprintf("%s · %s   %s", v.ColumnName(col), type2name(v.ColType(col)), where), where
}

// filterLine describes the filter on the cursor's column, or says that there
// are others. It is empty when there are none.
func filterLine(v *ViewState, width int) string {
	if !v.Filtered() {
		return ""
	}
	parts := []string{fmt.Sprintf("🔎 %d filters active", v.FilterCount()), "Navigate to filtered column and press 'r' to remove"}
	_, col := v.Cursor()
	if spec, there := v.FilterAt(col); there {
		parts = []string{
			fmt.Sprintf("🔎 Filter Active: [%s] %s \"%s\"", v.ColumnName(col), spec.Operator, spec.Query),
			fmt.Sprintf("%d filters total", v.FilterCount()),
			"Press 'r' to remove this filter",
		}
	}
	for ; len(parts) > 1; parts = parts[:len(parts)-1] {
		if line := strings.Join(parts, "  |  "); cellWidth(line) <= width {
			return line
		}
	}
	return cutToWidth(parts[0], width)
}

// loadingStatus renders the progress of a load, in full and without the bar. A
// source whose size is known gets a determinate bar; a stream or a compressed
// file, whose total cannot be known ahead of time, gets a spinner and a row
// tally.
func loadingStatus(rows int, loaded, total int64, tick int) (full, short string) {
	if total <= 0 {
		frame := spinnerFrames[(tick/spinnerTicksPerFrame)%len(spinnerFrames)]
		full = fmt.Sprintf("%c  Loading  %s rows", frame, formatCount(rows))
		return full, full
	}

	percent := min(float64(loaded)*100/float64(total), 100)
	short = fmt.Sprintf("%.1f%%  %s rows", percent, formatCount(rows))
	full = fmt.Sprintf("%s %5.1f%%  %s rows", progressBar(percent, progressBarWidth), percent, formatCount(rows))
	return full, short
}

// framedTable is the main page: the table with the footer's text around it. It
// composes that text as it is painted, for the sheet on screen.
type framedTable struct{ *tview.Frame }

func (t framedTable) Draw(screen tcell.Screen) {
	_, _, width, _ := t.GetInnerRect()
	text := foot.layout(sheets.active(), width, time.Now())

	t.Clear()
	if text.filters != "" {
		t.AddText(escapeMarkup(text.filters), true, tview.AlignCenter, filterStripColor)
	}
	if text.notice == nil {
		t.AddText(text.line(width), false, tview.AlignLeft, footerLeftColor)
	}
	for _, line := range slices.Backward(text.notice) { // the frame stacks them upwards
		t.AddText(line, false, tview.AlignLeft, footerLeftColor)
	}
	t.Frame.Draw(screen)
}
