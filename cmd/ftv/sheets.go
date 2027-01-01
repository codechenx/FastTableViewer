package main

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

const emptySheetStatus = "This sheet is empty"

// sheet is one table the input offers. A workbook has several; a text file or
// a pipe is a single one. It keeps its own ViewState and cursor, so leaving a
// sheet and coming back finds it as it was.
type sheet struct {
	name   string
	hidden bool // hidden in Excel: listed by 'o', passed over by Tab
	open   func() (Source, error)

	view     *ViewState // nil until visited, and again after a failed load
	progress *LoadProgress

	// Where the scroll was when the sheet was last left, and whether the user
	// had moved.
	rowOffset, colOffset int
	moved                bool

	filtersRemoved int // how many matched nothing once every row was in

	from int // the sheet to go back to if this one fails to load
}

// sheetSet is every sheet of the input and which one is on screen. Like
// ViewState it is reached only from the event loop once that is running.
type sheetSet struct {
	list    []*sheet
	current int
}

// openInput opens a file as a set of sheets, starting on the one asked for.
func openInput(fn, want string) (*sheetSet, error) {
	isBook, err := isWorkbook(fn)
	if err != nil {
		return nil, err
	}
	if !isBook {
		if want != "" {
			return nil, errors.New("--sheet only applies to an Excel workbook")
		}
		src, err := openFileSource(fn)
		if err != nil {
			return nil, err
		}
		return singleSheet(src), nil
	}

	book, err := openWorkbook(fn)
	if err != nil {
		return nil, err
	}
	set := &sheetSet{}
	for i, info := range book.sheets {
		set.list = append(set.list, &sheet{
			name:   info.name,
			hidden: info.hidden,
			open:   func() (Source, error) { return book.source(i) },
		})
	}
	if set.current, err = findSheet(set.list, want); err != nil {
		_ = book.Close()
		return nil, err
	}
	return set, nil
}

// singleSheet wraps an input that is just one table.
func singleSheet(src Source) *sheetSet {
	return &sheetSet{list: []*sheet{{open: func() (Source, error) { return src, nil }}}}
}

// findSheet resolves --sheet. A name wins over a position, since a sheet may
// well be called "2024". With nothing asked for, it is the first visible one.
func findSheet(list []*sheet, want string) (int, error) {
	if want == "" {
		return max(slices.IndexFunc(list, func(s *sheet) bool { return !s.hidden }), 0), nil
	}
	if i := slices.IndexFunc(list, func(s *sheet) bool { return strings.EqualFold(s.name, want) }); i >= 0 {
		return i, nil
	}
	if n, err := strconv.Atoi(want); err == nil && n >= 1 && n <= len(list) {
		return n - 1, nil
	}
	names := make([]string, len(list))
	for i, s := range list {
		names[i] = s.name
	}
	return 0, errors.New("there is no sheet " + want + "; the workbook has " + strings.Join(names, ", "))
}

func (set *sheetSet) active() *sheet { return set.list[set.current] }

// step returns the sheet delta places along, wrapping and passing over hidden
// ones. It is the current sheet when there is nowhere to go.
func (set *sheetSet) step(delta int) int {
	n := len(set.list)
	for i := 1; i < n; i++ {
		next := ((set.current+i*delta)%n + n) % n
		if !set.list[next].hidden {
			return next
		}
	}
	return set.current
}

// prepare opens the sheet and gives it an empty table for the load to fill.
func (s *sheet) prepare() (Intake, error) {
	src, err := s.open()
	if err != nil {
		return Intake{}, err
	}
	b := createNewBuffer()
	applyFreezeMode(b, args.Header)
	s.view = NewViewState(b)
	s.progress = &LoadProgress{TotalBytes: src.Size} // known before the first rows are in
	return Intake{Source: src, Config: args.intakeConfig(), OnProgress: s.progress.Set}, nil
}

// status is the footer message for a sheet that has just come on screen.
func (s *sheet) status() string {
	rows, loaded, total, complete := s.progress.Snapshot()
	switch {
	case !complete:
		return buildLoadingStatus(rows, loaded, total, 0)
	case s.filtersRemoved == 1:
		return "No rows match, so the filter was removed"
	case s.filtersRemoved > 1:
		return "No rows match, so " + I2S(s.filtersRemoved) + " filters were removed"
	case rows == 0:
		return emptySheetStatus
	}
	return "Loaded " + formatCount(rows) + " rows"
}

// switchSheet puts another sheet on screen, loading it if this is the first
// visit. A load left behind carries on in the background.
func switchSheet(index int) {
	if index == sheets.current {
		return
	}
	next := sheets.list[index]
	if next.view == nil {
		intake, err := next.prepare()
		if err != nil {
			showNotice(err.Error())
			return
		}
		next.from = sheets.current
		next.rowOffset, next.colOffset, next.moved, next.filtersRemoved = 0, 0, false, 0
		b, done := next.view.BeginLoad(), make(chan error, 1)
		go func() { done <- intake.Into(b) }()
		go refreshWhileLoading(app, next, done, nil)
	}

	left := sheets.active()
	left.rowOffset, left.colOffset = bufferTable.GetOffset()
	left.moved = userMovedCursor
	showSheet(index)
}

// showSheet points the screen at a sheet and restores its cursor.
func showSheet(index int) {
	sheets.current = index
	s := sheets.active()
	view = s.view

	bufferTable.SetFixed(view.Freeze())
	fileNameStr = buildFileInfoStr()
	statusMessage = s.status()
	s.filtersRemoved = 0              // said once
	bufferTable.Select(view.Cursor()) // repaints the footer
	bufferTable.SetOffset(s.rowOffset, s.colOffset)
	userMovedCursor = s.moved
	placeCursor()
}

// failSheet drops a sheet whose load failed, so that choosing it again starts
// over, and goes back to where the user came from if they are still on it. With
// no other sheet loaded there is nothing to show, which ends the program.
func failSheet(s *sheet, err error) {
	s.view = nil
	if sheets.active() != s {
		return
	}
	// A dialog left open would act on a table that is gone.
	for name, _ := UI.GetFrontPage(); name != "main"; name, _ = UI.GetFrontPage() {
		UI.RemovePage(name)
	}
	app.SetFocus(bufferTable)

	back := s.from
	if sheets.list[back].view == nil {
		back = slices.IndexFunc(sheets.list, func(other *sheet) bool { return other.view != nil })
	}
	if back < 0 {
		fatalError(err)
		return
	}
	showSheet(back)
	showNotice(err.Error())
}

// handleSheetKey acts on the keys that move between sheets. It reports whether
// the key was one of them, and leaves them alone when there is only one sheet.
func handleSheetKey(event *tcell.EventKey) bool {
	if len(sheets.list) < 2 {
		return false
	}
	switch {
	case event.Key() == tcell.KeyTab:
		switchSheet(sheets.step(1))
	case event.Key() == tcell.KeyBacktab:
		switchSheet(sheets.step(-1))
	case event.Key() == tcell.KeyRune && event.Rune() == 'o':
		showSheetPicker()
	default:
		return false
	}
	return true
}

// showSheetPicker lists every sheet, hidden ones included.
func showSheetPicker() {
	list := tview.NewList().ShowSecondaryText(false)
	for _, s := range sheets.list {
		label := s.name
		if s.hidden {
			label += " (hidden)"
		}
		list.AddItem(escapeMarkup(label), "", 0, nil)
	}
	list.SetCurrentItem(sheets.current)
	closePicker := func() {
		UI.RemovePage("sheetPicker")
		app.SetFocus(bufferTable)
	}
	list.SetSelectedFunc(func(index int, _, _ string, _ rune) {
		closePicker()
		switchSheet(index)
	})
	list.SetBorder(true).SetTitle(" Sheets ")
	list.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape {
			closePicker()
			return nil
		}
		if event.Key() == tcell.KeyRune {
			switch event.Rune() {
			case 'q':
				closePicker()
			case 'j':
				list.SetCurrentItem(min(list.GetCurrentItem()+1, list.GetItemCount()-1))
			case 'k':
				list.SetCurrentItem(max(list.GetCurrentItem()-1, 0))
			}
			return nil
		}
		return event
	})
	picker := tview.NewFrame(list).SetBorders(0, 0, 0, 0, 0, 0).
		AddText("Enter open · Esc or q cancel", false, tview.AlignLeft, footerLeftColor)
	UI.AddPage("sheetPicker", picker, true, true)
	app.SetFocus(list)
}

// newSheetStrip is the row of sheet names under the table. It is composed as
// it is painted, so it always fits the terminal.
func newSheetStrip() *tview.Box {
	strip := tview.NewBox()
	// A box takes the focus when clicked, and this one answers to no keys.
	strip.SetMouseCapture(func(action tview.MouseAction, _ *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		return action, nil
	})
	strip.SetDrawFunc(func(screen tcell.Screen, x, y, width, height int) (int, int, int, int) {
		names, count := sheetStrip(sheets, width)
		tview.Print(screen, names, x, y, width, tview.AlignCenter, footerCentreColor)
		tview.Print(screen, count, x, y, width, tview.AlignRight, footerRightColor)
		return x, y, width, height
	})
	return strip
}

// sheetStrip composes the sheet names that fit in width, always including the
// current one, and the position among them.
func sheetStrip(set *sheetSet, width int) (names, count string) {
	var shown []*sheet
	current := 0
	for i, s := range set.list {
		if i == set.current {
			current = len(shown)
		}
		if !s.hidden || i == set.current {
			shown = append(shown, s)
		}
	}
	count = " " + strconv.Itoa(current+1) + "/" + strconv.Itoa(len(shown))

	// The names are centred, so what the count takes on the right is lost on
	// the left as well.
	const gap, more = 3, 2 // cells between names, and for each "‹ " or " ›"
	room := width - 2*len(count) - 2*more

	label := func(i int) string {
		if i == current {
			return "[" + shown[i].name + "]"
		}
		return shown[i].name
	}
	size := func(i int) int { return tview.TaggedStringWidth(escapeMarkup(label(i))) }

	first, last := current, current
	used := size(current)
	if used > room {
		// Not even the current name fits whole.
		cut := []rune(label(current))
		for len(cut) > 0 && tview.TaggedStringWidth(escapeMarkup(string(cut))) > room {
			cut = cut[:len(cut)-1]
		}
		return escapeMarkup(string(cut)), count
	}
	for grew := true; grew; {
		grew = false
		if last+1 < len(shown) && used+gap+size(last+1) <= room {
			last++
			used += gap + size(last)
			grew = true
		}
		if first > 0 && used+gap+size(first-1) <= room {
			first--
			used += gap + size(first)
			grew = true
		}
	}

	parts := make([]string, 0, last-first+1)
	for i := first; i <= last; i++ {
		text := escapeMarkup(label(i))
		if i == current {
			text = "[#ff9632::b]" + text + "[-::-]"
		}
		parts = append(parts, text)
	}
	names = strings.Join(parts, strings.Repeat(" ", gap))
	if first > 0 {
		names = "‹ " + names
	}
	if last < len(shown)-1 {
		names += " ›"
	}
	return names, count
}
