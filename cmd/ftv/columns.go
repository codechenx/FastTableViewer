package main

import (
	"errors"
	"fmt"
	"slices"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// ConfigureColumns applies CLI choices without discarding input fields.
func (v *ViewState) ConfigureColumns(show, hide []int) error {
	if err := checkColumnSelection(show, hide); err != nil {
		return err
	}
	v.requested = slices.Clone(show)
	v.hidden = map[int]bool{}
	for _, column := range hide {
		v.hidden[column-1] = true
	}
	count := v.fileCols
	v.fileCols, v.shown = 0, nil
	v.growColumns(count)
	return nil
}

func checkColumnSelection(show, hide []int) error {
	if len(show) > 0 && len(hide) > 0 {
		return errors.New("you can only set visible column or hidden column")
	}
	for _, columns := range [][]int{show, hide} {
		for _, column := range columns {
			if column <= 0 {
				return fmt.Errorf("column number %d does not exist", column)
			}
		}
	}
	return nil
}

// A requested column may arrive in a later streamed row, so check bounds at EOF.
func validateLoadedColumns(b *Buffer) error {
	_, count := b.dims()
	if count == 0 {
		return nil
	}
	columns, err := getVisCol(args.ShowNum, args.HideNum, count)
	if err != nil {
		return err
	}
	if len(columns) == 0 {
		return errors.New("at least one column must remain visible")
	}
	return nil
}

// growColumns takes in the columns that a load has added to make count, and
// reports whether there were any.
func (v *ViewState) growColumns(count int) bool {
	if count == v.fileCols {
		return false
	}
	for file := v.fileCols; file < count; file++ {
		if len(v.requested) > 0 && !slices.Contains(v.requested, file+1) {
			v.hidden[file] = true
		}
		if !v.hidden[file] {
			v.shown = append(v.shown, file)
		}
	}
	v.fileCols = count
	return true
}

// FileColumn returns the file column behind a screen column, counting from
// zero, or -1 when there is none.
func (v *ViewState) FileColumn(col int) int {
	if col < 0 || col >= len(v.shown) {
		return -1
	}
	return v.shown[col]
}

// screenColumn returns where a file column is on screen, or -1 when it is not.
func (v *ViewState) screenColumn(file int) int { return slices.Index(v.shown, file) }

// ColumnName returns the header text for a column, falling back to its number.
func (v *ViewState) ColumnName(col int) string { return v.fileColumnName(v.FileColumn(col)) }

func (v *ViewState) fileColumnName(file int) string {
	if file < 0 {
		return ""
	}
	name, header := "Column "+I2S(file+1), v.headerRows()
	v.table.withRows(func(rows [][]string) {
		if header > 0 && len(rows) > 0 && file < len(rows[0]) {
			name = rows[0][file]
		}
	})
	return name
}

// fileColumn describes one column of the file, shown or not.
type fileColumn struct {
	name            string
	shown, filtered bool
}

// FileColumns describes every column of the file, in order.
func (v *ViewState) FileColumns() []fileColumn {
	columns := make([]fileColumn, v.fileCols)
	for file := range columns {
		_, filtered := v.filterOn(file)
		columns[file] = fileColumn{name: v.fileColumnName(file), shown: !v.hidden[file], filtered: filtered}
	}
	return columns
}

// HiddenColumns returns how many columns are not on screen.
func (v *ViewState) HiddenColumns() int { return v.fileCols - len(v.shown) }

// HideColumn hides one column.
func (v *ViewState) HideColumn(col int) error {
	file := v.FileColumn(col)
	if file < 0 {
		return nil
	}
	shown := make([]bool, v.fileCols)
	for i := range shown {
		shown[i] = !v.hidden[i] && i != file
	}
	return v.SetColumnVisibility(shown)
}

// SetColumnVisibility shows and hides file columns, as the picker lists them.
// Columns loaded since the picker opened keep their policy. The cursor stays on
// its column, or moves to the next one shown.
func (v *ViewState) SetColumnVisibility(shown []bool) error {
	if len(shown) > v.fileCols {
		return errors.New("column selection exceeds the input width")
	}
	var columns []int
	for file := 0; file < v.fileCols; file++ {
		if file < len(shown) && shown[file] || file >= len(shown) && !v.hidden[file] {
			columns = append(columns, file)
		}
	}
	if len(columns) == 0 {
		return errors.New("at least one column must remain visible")
	}

	cursor := v.FileColumn(v.cursorCol)
	v.shown = columns
	for file, visible := range shown {
		v.hidden[file] = !visible
	}
	v.cursorCol, _ = slices.BinarySearch(v.shown, cursor)
	v.clampCursor()
	v.current = v.matchAt(0)
	return nil
}

func hideSelectedColumn() {
	_, column := bufferTable.GetSelection()
	columnsChanged(view.HideColumn(column))
}

// columnsChanged repaints after a change of columns, or says why there was
// none. It reports whether it went through.
func columnsChanged(err error) bool {
	if err != nil {
		drawFooter(fileNameStr, err.Error(), cursorPosStr)
		return false
	}
	bufferTable.Select(view.Cursor())
	fileNameStr = buildFileInfoStr()
	drawFooter(fileNameStr, "Column visibility updated", cursorPosStr)
	return true
}

func showColumnPicker() {
	columns := view.FileColumns()
	list := tview.NewList().ShowSecondaryText(false)
	shown := make([]bool, len(columns))
	label := func(file int) string {
		mark := "☐"
		if shown[file] {
			mark = "☑"
		}
		text := fmt.Sprintf("%s %d %s", mark, file+1, columns[file].name)
		if columns[file].filtered {
			text += " (filtered)"
		}
		return escapeMarkup(text)
	}
	for file, column := range columns {
		shown[file] = column.shown
		list.AddItem(label(file), "", 0, nil)
	}
	_, column := bufferTable.GetSelection()
	list.SetCurrentItem(max(view.FileColumn(column), 0))
	closePicker := func() {
		UI.RemovePage("columnPicker")
		app.SetFocus(bufferTable)
	}
	toggle := func(column int) {
		shown[column] = !shown[column]
		list.SetItemText(column, label(column), "")
		list.SetTitle(" Columns ")
	}
	list.SetSelectedFunc(func(column int, _, _ string, _ rune) { toggle(column) })
	list.SetBorder(true).SetTitle(" Columns ")
	list.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyEscape:
			closePicker()
			return nil
		case tcell.KeyEnter:
			if columnsChanged(view.SetColumnVisibility(shown)) {
				closePicker()
			} else {
				list.SetTitle(" Keep at least one column visible ")
			}
			return nil
		case tcell.KeyRune:
			switch event.Rune() {
			case 'q':
				closePicker()
				return nil
			case ' ':
				toggle(list.GetCurrentItem())
				return nil
			case 'j':
				list.SetCurrentItem(min(list.GetCurrentItem()+1, len(columns)-1))
				return nil
			case 'k':
				list.SetCurrentItem(max(list.GetCurrentItem()-1, 0))
				return nil
			}
		}
		return event
	})
	picker := tview.NewFrame(list).SetBorders(0, 0, 0, 0, 0, 0).
		AddText("Space toggle · Enter apply · Esc or q cancel", false, tview.AlignLeft, footerLeftColor)
	UI.AddPage("columnPicker", picker, true, true)
	app.SetFocus(list)
}
