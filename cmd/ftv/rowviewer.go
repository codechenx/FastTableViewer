package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

func rowViewerText(text string) string {
	var out strings.Builder
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			quoted := strconv.QuoteRune(r)
			out.WriteString(quoted[1 : len(quoted)-1])
		} else {
			out.WriteRune(r)
		}
	}
	return escapeMarkup(out.String())
}

func showRowViewer(row, column int) {
	first, _ := view.Freeze()
	if view.DataRows() == 0 || visibleCols() == 0 {
		return
	}
	// The dialog shows the row under the table's cursor and moves it along, so
	// that when a load ends and sorts the rows, both stay on the same one.
	bufferTable.Select(max(row, first), column)
	userMovedCursor = true
	reader := tview.NewTextView().
		SetDynamicColors(true).
		SetRegions(true).
		SetWrap(true).
		SetWordWrap(true).
		SetScrollable(true)
	reader.SetTextStyle(tcell.StyleDefault.Foreground(cellTextColor).Background(backdropColor))
	reader.SetBorder(true).
		SetBackgroundColor(backdropColor).
		SetBorderColor(footerCentreColor).
		SetTitleColor(headerTextColor)
	reader.SetMouseCapture(func(action tview.MouseAction, event *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		// Keep the grid-selected field highlighted while allowing mouse scrolling.
		if action == tview.MouseLeftClick {
			return action, nil
		}
		return action, event
	})

	show := func() {
		row, column := view.Cursor()
		var text strings.Builder
		for col := range visibleCols() {
			value, _ := view.Cell(row, col)
			labelStyle := fmt.Sprintf("[#%06x::b]", headerTextColor.Hex())
			if col == column {
				// TextView reverses highlighted colors; store the table selection in reverse.
				labelStyle = fmt.Sprintf("[#%06x:white:b]", selectedCellBackColor.Hex())
			}
			fmt.Fprintf(&text, "[\"field-%d\"]%s%d %s[-:-:-][\"\"]\n%s\n\n",
				col, labelStyle, view.FileColumn(col)+1, rowViewerText(view.ColumnName(col)), rowViewerText(value))
		}
		reader.SetText(text.String())
		reader.SetTitle(fmt.Sprintf(" Row %d/%d · n next · p previous · Esc close ", row-first+1, view.DataRows()))
		reader.Highlight("field-" + I2S(column)).ScrollToHighlight()
	}
	reader.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape || event.Key() == tcell.KeyRune && event.Rune() == 'q' {
			UI.RemovePage("rowViewer")
			app.SetFocus(bufferTable)
			return nil
		}
		if event.Key() == tcell.KeyRune {
			row, column := view.Cursor()
			switch event.Rune() {
			case 'n':
				if row+1 < visibleRows() {
					bufferTable.Select(row+1, column)
					show()
				}
				return nil
			case 'p':
				if row > first {
					bufferTable.Select(row-1, column)
					show()
				}
				return nil
			}
		}
		return event
	})
	show()
	UI.AddPage("rowViewer", reader, true, true)
	app.SetFocus(reader)
}
