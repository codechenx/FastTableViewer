package main

import (
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// backdropColor dims whatever a dialog is covering.
var backdropColor = tcell.NewRGBColor(12, 14, 18)

// backdrop returns a spacer that actually paints. A nil Flex item is skipped
// entirely, which is why the table showed through around a panel.
func backdrop() *tview.Box {
	return tview.NewBox().SetBackgroundColor(backdropColor)
}

// visibleRows and visibleCols are the bounds navigation clamps against.
func visibleRows() int { rows, _ := view.Dims(); return rows }
func visibleCols() int { _, cols := view.Dims(); return cols }

// keyWorksNow reports whether what a key needs is on screen, and if not, why
// when that is worth saying. Nearly every key acts on a cell or its column.
func keyWorksNow(event *tcell.EventKey) (works bool, why string) {
	among := func(keys string) bool {
		return event.Key() == tcell.KeyRune && strings.ContainsRune(keys, event.Rune())
	}
	rows, cols := view.Dims()
	switch {
	case among("?q"):
		return true, ""
	case rows == 0 && view.Filtered():
		return among("fr"), "" // the filter that left nothing can still be changed
	case rows == 0:
		return false, ""
	case cols == 0:
		return among("c"), waitingForColumns
	}
	return true, ""
}

// add stats data to stats table
func drawStats(summaryData [][]string, t *tview.Table) {
	t.Clear()
	rows, cols := len(summaryData), len(summaryData[0])

	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			color := tcell.ColorWhite
			backgroundColor := tcell.ColorDefault

			// Modern styling: alternate row colors for better readability
			if r%2 == 1 {
				backgroundColor = tcell.NewRGBColor(20, 20, 30)
			}

			// Highlight stat labels with accent color
			if c == 0 {
				color = tcell.NewRGBColor(100, 200, 255) // Soft blue for labels
			}

			t.SetCell(r, c,
				tview.NewTableCell(escapeMarkup(summaryData[r][c])).
					SetTextColor(color).
					SetBackgroundColor(backgroundColor).
					SetAlign(tview.AlignLeft))
		}
	}
}

// draw app UI
func drawUI() error {
	if err := view.ConfigureColumns(args.ShowNum, args.HideNum); err != nil {
		return err
	}
	view.RowsArrived()
	view.SetCursor(0, 0)

	//bufferTable init with modern styling
	bufferTable = tview.NewTable()
	bufferTable.SetContent(bufferContent{})
	bufferTable.SetSelectable(true, true)
	bufferTable.SetBorders(false)
	bufferTable.SetSeparator(tview.Borders.Vertical)             // Add subtle vertical separators
	bufferTable.SetBordersColor(tcell.NewRGBColor(60, 100, 140)) // Subtle blue borders
	bufferTable.Select(0, 0)
	bufferTable.SetSelectedStyle(tcell.Style{}.
		Foreground(tcell.ColorWhite).
		Background(selectedCellBackColor).
		Attributes(tcell.AttrBold))

	//main page init with modern styling
	var body tview.Primitive = dataTable{bufferTable}
	if len(sheets.list) > 1 {
		body = tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(body, 0, 1, true).
			AddItem(newSheetStrip(), 1, 0, false)
	}
	mainPage := framedTable{tview.NewFrame(body).SetBorders(0, 0, 0, 0, 0, 0)}
	// A click beside a dialog would otherwise reach the table behind it, and take
	// the keys there with it.
	mainPage.SetMouseCapture(func(action tview.MouseAction, event *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		if page, _ := UI.GetFrontPage(); page != "main" {
			return action, nil
		}
		return action, event
	})

	//UI init - add pages to UI container
	UI = tview.NewPages()
	UI.AddPage("main", mainPage, true, true)

	//bufferTable Event
	//bufferTable update cursor position
	bufferTable.SetSelectionChangedFunc(func(row int, column int) {
		// Mark that user has moved cursor if they moved from initial position (0,0)
		if !userMovedCursor && (row != 0 || column != 0) {
			userMovedCursor = true
		}

		view.SetCursor(row, column)
	})

	//bufferTable HotKey Event
	bufferTable.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		foot.userActed()
		if handleSheetKey(event) {
			return nil
		}
		if works, why := keyWorksNow(event); !works {
			if why != "" {
				foot.say("%s", why)
			}
			return nil
		}
		if event.Key() == tcell.KeyEnter {
			row, column := bufferTable.GetSelection()
			showRowViewer(row, column)
			return nil
		}
		// Mark that user is interacting with cursor movement keys
		if event.Key() == tcell.KeyUp || event.Key() == tcell.KeyDown ||
			event.Key() == tcell.KeyLeft || event.Key() == tcell.KeyRight ||
			event.Key() == tcell.KeyHome || event.Key() == tcell.KeyEnd ||
			event.Key() == tcell.KeyPgUp || event.Key() == tcell.KeyPgDn ||
			(event.Key() == tcell.KeyRune && (event.Rune() == 'h' || event.Rune() == 'j' ||
				event.Rune() == 'k' || event.Rune() == 'l')) {
			userMovedCursor = true
		}

		if event.Key() == tcell.KeyRune && event.Rune() == 'c' {
			showColumnPicker()
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'x' {
			hideSelectedColumn()
			return nil
		}

		// Vim-like navigation
		// h - move left
		if event.Key() == tcell.KeyRune && event.Rune() == 'h' {
			row, col := bufferTable.GetSelection()
			if col > 0 {
				bufferTable.Select(row, col-1)
			}
			return nil
		}

		// l - move right
		if event.Key() == tcell.KeyRune && event.Rune() == 'l' {
			row, col := bufferTable.GetSelection()
			if col < visibleCols()-1 {
				bufferTable.Select(row, col+1)
			}
			return nil
		}

		// j - move down
		if event.Key() == tcell.KeyRune && event.Rune() == 'j' {
			row, col := bufferTable.GetSelection()
			if row < visibleRows()-1 {
				bufferTable.Select(row+1, col)
			}
			return nil
		}

		// k - move up
		if event.Key() == tcell.KeyRune && event.Rune() == 'k' {
			row, col := bufferTable.GetSelection()
			if row > 0 {
				bufferTable.Select(row-1, col)
			}
			return nil
		}

		// gg - go to first row
		if event.Key() == tcell.KeyRune && event.Rune() == 'g' {
			if pressedGTwice() {
				_, col := bufferTable.GetSelection()
				_, colOffset := bufferTable.GetOffset()
				bufferTable.Select(0, col)
				bufferTable.SetOffset(0, colOffset)
			}
			return nil
		}

		// G - go to last row
		if event.Key() == tcell.KeyRune && event.Rune() == 'G' {
			_, col := bufferTable.GetSelection()
			bufferTable.Select(visibleRows()-1, col)
			return nil
		}

		// Ctrl+d - page down (half page)
		if event.Key() == tcell.KeyCtrlD {
			row, col := bufferTable.GetSelection()
			newRow := row + 10 // Move 10 rows down
			if rows := visibleRows(); newRow >= rows {
				newRow = rows - 1
			}
			bufferTable.Select(newRow, col)
			return nil
		}

		// Ctrl+u - page up (half page)
		if event.Key() == tcell.KeyCtrlU {
			row, col := bufferTable.GetSelection()
			newRow := row - 10 // Move 10 rows up
			if newRow < 0 {
				newRow = 0
			}
			bufferTable.Select(newRow, col)
			return nil
		}

		// 0 - go to first column
		if event.Key() == tcell.KeyRune && event.Rune() == '0' {
			row, _ := bufferTable.GetSelection()
			bufferTable.Select(row, 0)
			return nil
		}

		// $ - go to last column
		if event.Key() == tcell.KeyRune && event.Rune() == '$' {
			row, _ := bufferTable.GetSelection()
			bufferTable.Select(row, visibleCols()-1)
			return nil
		}

		// w - move to next column (word forward)
		if event.Key() == tcell.KeyRune && event.Rune() == 'w' {
			row, col := bufferTable.GetSelection()
			if col < visibleCols()-1 {
				bufferTable.Select(row, col+1)
			}
			return nil
		}

		// b - move to previous column (word backward)
		if event.Key() == tcell.KeyRune && event.Rune() == 'b' {
			row, col := bufferTable.GetSelection()
			if col > 0 {
				bufferTable.Select(row, col-1)
			}
			return nil
		}

		// / - search functionality
		if event.Key() == tcell.KeyRune && event.Rune() == '/' {
			// Create search form
			form := tview.NewForm()
			form.AddInputField("Search:", "", 40, nil, nil)
			form.AddCheckbox("Use Regex:", view.SearchSpec().Operator == opRegex, nil)
			form.AddCheckbox("Case Sensitive:", false, nil)
			form.GetFormItem(1).(*tview.Checkbox).SetLabelColor(tcell.NewRGBColor(180, 220, 220))
			form.GetFormItem(2).(*tview.Checkbox).SetLabelColor(tcell.NewRGBColor(180, 220, 220))
			form.GetFormItem(1).(*tview.Checkbox).SetFieldBackgroundColor(tcell.NewRGBColor(80, 80, 100)).SetFieldTextColor(tcell.NewRGBColor(0, 255, 255))
			form.GetFormItem(2).(*tview.Checkbox).SetFieldBackgroundColor(tcell.NewRGBColor(80, 80, 100)).SetFieldTextColor(tcell.NewRGBColor(0, 255, 255))

			// Define search execution function to avoid duplication
			executeSearch := func() {
				query := form.GetFormItem(0).(*tview.InputField).GetText()
				useRegex := form.GetFormItem(1).(*tview.Checkbox).IsChecked()
				caseSensitive := form.GetFormItem(2).(*tview.Checkbox).IsChecked()
				if query != "" {
					operator := opContains
					if useRegex {
						operator = opRegex
					}
					found, err := view.Search(MatchSpec{Query: query, Operator: operator, CaseSensitive: caseSensitive})
					if err != nil {
						showPatternError(form, err)
						return
					}

					if match, ok := view.CurrentMatch(); ok {
						bufferTable.Select(match.Row, match.Col)
						searchMode := "matches"
						if useRegex {
							searchMode = "regex matches"
						}
						foot.say("Found %d %s (1/%d)", found, searchMode, found)
					} else {
						foot.say("No matches found")
					}
				}
				UI.HidePage("searchModal")
				app.SetFocus(bufferTable)
			}
			form.AddButton("Search", executeSearch)
			form.AddButton("Cancel", func() {
				UI.HidePage("searchModal")
				app.SetFocus(bufferTable)
			})
			form.SetButtonsAlign(tview.AlignCenter)
			form.SetBorder(true)
			title := " 🔍 Search - Tab to navigate, Enter to search, Esc to cancel "
			form.SetTitle(title)
			form.SetTitleAlign(tview.AlignCenter)
			form.SetBorderColor(tcell.NewRGBColor(0, 200, 255)) // Bright Blue
			form.SetBackgroundColor(tcell.NewRGBColor(20, 30, 40))
			form.SetLabelColor(tcell.NewRGBColor(180, 220, 220))
			form.SetFieldBackgroundColor(tcell.NewRGBColor(30, 40, 50))
			form.SetFieldTextColor(tcell.ColorWhite)
			form.SetButtonBackgroundColor(tcell.NewRGBColor(0, 200, 255))
			form.SetButtonTextColor(tcell.ColorBlack)
			searchButton := form.GetButton(0)
			searchButton.SetActivatedStyle(tcell.Style{}.
				Background(tcell.NewRGBColor(80, 120, 160)).
				Foreground(tcell.ColorWhite))
			cancelButton := form.GetButton(1)
			cancelButton.SetActivatedStyle(tcell.Style{}.
				Background(tcell.NewRGBColor(80, 120, 160)).
				Foreground(tcell.ColorWhite))

			// Handle Escape and Enter keys on form
			form.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
				if event.Key() == tcell.KeyEscape {
					UI.HidePage("searchModal")
					app.SetFocus(bufferTable)
					return nil
				}
				if event.Key() == tcell.KeyEnter {
					itemIndex, buttonIndex := form.GetFocusedItemIndex()
					if buttonIndex >= 0 {
						return event // for the button to answer
					}
					if itemIndex >= 0 {
						item := form.GetFormItem(itemIndex)
						if checkbox, ok := item.(*tview.Checkbox); ok {
							checkbox.SetChecked(!checkbox.IsChecked())
							return nil
						}
					}
					executeSearch()
					return nil
				}
				return event
			})

			// Create centered modal overlay
			searchModal := tview.NewFlex().
				AddItem(nil, 0, 1, false).
				AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
					AddItem(nil, 0, 1, false).
					AddItem(form, 11, 1, true).
					AddItem(nil, 0, 1, false), 60, 1, true).
				AddItem(nil, 0, 1, false)

			UI.AddPage("searchModal", searchModal, true, true)
			UI.ShowPage("searchModal")
			app.SetFocus(form)
			return nil
		}

		// Navigate to next search result
		if event.Key() == tcell.KeyRune && event.Rune() == 'n' {
			if match, ok := view.NextMatch(); ok {
				bufferTable.Select(match.Row, match.Col)
				foot.say("Match %d/%d", view.MatchIndex(), view.MatchCount())
			} else if view.Searching() {
				foot.say("No search results. Press / to search")
			}
			return nil
		}

		// Navigate to previous search result
		if event.Key() == tcell.KeyRune && event.Rune() == 'N' {
			if match, ok := view.PrevMatch(); ok {
				bufferTable.Select(match.Row, match.Col)
				foot.say("Match %d/%d", view.MatchIndex(), view.MatchCount())
			} else if view.Searching() {
				foot.say("No search results. Press / to search")
			}
			return nil
		}

		// Escape - clear search highlighting
		if event.Key() == tcell.KeyEscape {
			if view.Searching() {
				view.ClearSearch()
				foot.say("Search cleared")
			}
			return nil
		}

		// f - column filter functionality
		if event.Key() == tcell.KeyRune && event.Rune() == 'f' {
			_, column := bufferTable.GetSelection()

			// Create filter form
			filterForm := tview.NewForm()

			// Operator selection
			operators := matchOperators
			selectedOperatorIndex := 0

			// Value input
			query := ""
			caseSensitive := false

			if opts, exists := view.FilterAt(column); exists {
				query = opts.Query
				caseSensitive = opts.CaseSensitive
				for i, op := range operators {
					if op == opts.Operator {
						selectedOperatorIndex = i
						break
					}
				}
			}

			filterForm.AddDropDown("Operator:", operators, selectedOperatorIndex, func(option string, optionIndex int) {
				selectedOperatorIndex = optionIndex
			})
			filterForm.AddInputField("Value:", query, 40, nil, nil)
			filterForm.AddCheckbox("Case Sensitive:", caseSensitive, func(checked bool) {
				caseSensitive = checked
			})
			filterForm.GetFormItem(2).(*tview.Checkbox).SetLabelColor(tcell.NewRGBColor(180, 220, 220))
			filterForm.GetFormItem(2).(*tview.Checkbox).SetFieldBackgroundColor(tcell.NewRGBColor(80, 80, 100)).SetFieldTextColor(tcell.NewRGBColor(0, 255, 255))

			applyFilter := func() {
				query = filterForm.GetFormItem(1).(*tview.InputField).GetText()
				operator := operators[selectedOperatorIndex]

				if query != "" {
					foot.say("Filtering...")
					app.ForceDraw()

					rows, kept, err := view.ApplyFilter(column, FilterOptions{
						Query:         query,
						Operator:      operator,
						CaseSensitive: caseSensitive,
					})
					if err != nil {
						foot.say("The filter was not applied")
						showPatternError(filterForm, err)
						return
					}
					if kept {
						bufferTable.Select(0, column) // Stay at same column, go to first row
					}
					switch {
					case !kept:
						foot.say("No rows match filters")
					case rows == 0:
						foot.say("No matches yet (%d filters active, r to reset)", view.FilterCount())
					default:
						foot.say("Filtered: %d rows match (%d filters active, r to reset)", rows, view.FilterCount())
					}
				} else if view.ClearFilter(column) {
					// An empty query removes this column's filter.
					bufferTable.Select(0, column) // Stay at same column
					if view.Filtered() {
						foot.say("Filter removed: %d rows match (%d filters active)", view.DataRows(), view.FilterCount())
					} else {
						foot.say("All filters cleared - showing all rows")
					}
				}
				UI.HidePage("filterModal")
				app.SetFocus(bufferTable)
			}

			filterForm.AddButton("Filter", applyFilter)
			filterForm.AddButton("Cancel", func() {
				UI.HidePage("filterModal")
				app.SetFocus(bufferTable)
			})
			filterForm.SetButtonsAlign(tview.AlignCenter)
			filterForm.SetBorder(true)

			filterTitle := fmt.Sprintf(" 🔎 Filter Column %d - Enter to filter, Esc to cancel ", view.FileColumn(column)+1)
			if _, exists := view.FilterAt(column); exists {
				filterTitle = fmt.Sprintf(" 🔎 Edit Filter for Column %d (empty value to remove) - Enter to apply, Esc to cancel ", view.FileColumn(column)+1)
			}
			filterForm.SetTitle(filterTitle)
			filterForm.SetTitleAlign(tview.AlignCenter)
			filterForm.SetBorderColor(tcell.NewRGBColor(0, 200, 255)) // Bright Blue
			filterForm.SetBackgroundColor(tcell.NewRGBColor(20, 30, 40))
			filterForm.SetLabelColor(tcell.NewRGBColor(180, 220, 220))
			filterForm.SetFieldBackgroundColor(tcell.NewRGBColor(30, 40, 50))
			filterForm.SetFieldTextColor(tcell.ColorWhite)
			filterForm.SetButtonBackgroundColor(tcell.NewRGBColor(0, 200, 255))
			filterForm.SetButtonTextColor(tcell.ColorBlack)
			filterButton := filterForm.GetButton(0)
			filterButton.SetActivatedStyle(tcell.Style{}.
				Background(tcell.NewRGBColor(80, 120, 160)).
				Foreground(tcell.ColorWhite))
			cancelButton := filterForm.GetButton(1)
			cancelButton.SetActivatedStyle(tcell.Style{}.
				Background(tcell.NewRGBColor(80, 120, 160)).
				Foreground(tcell.ColorWhite))

			// Handle Escape and Enter keys on form
			filterForm.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
				if event.Key() == tcell.KeyEscape {
					UI.HidePage("filterModal")
					app.SetFocus(bufferTable)
					return nil
				}
				if event.Key() == tcell.KeyEnter {
					itemIndex, buttonIndex := filterForm.GetFocusedItemIndex()
					if buttonIndex >= 0 {
						return event // for the button to answer
					}
					// If the dropdown has focus, let it handle the Enter key.
					if itemIndex >= 0 {
						if item := filterForm.GetFormItem(itemIndex); item != nil {
							if _, ok := item.(*tview.DropDown); ok {
								return event
							}
							if checkbox, ok := item.(*tview.Checkbox); ok {
								checkbox.SetChecked(!checkbox.IsChecked())
								return nil
							}
						}
					}
					// if dropdown is open, pass enter to it
					if _, ok := app.GetFocus().(*tview.List); ok {
						return event
					}
					applyFilter()
					return nil
				}
				return event
			})

			// Create centered modal overlay
			filterModal := tview.NewFlex().
				AddItem(nil, 0, 1, false).
				AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
					AddItem(nil, 0, 1, false).
					AddItem(filterForm, 13, 1, true).
					AddItem(nil, 0, 1, false), 80, 1, true).
				AddItem(nil, 0, 1, false)

			UI.AddPage("filterModal", filterModal, true, true)
			UI.ShowPage("filterModal")
			app.SetFocus(filterForm)
			return nil
		}

		// r - reset filter for current column
		if event.Key() == tcell.KeyRune && event.Rune() == 'r' {
			if view.Filtered() {
				_, column := bufferTable.GetSelection()

				if view.ClearFilter(column) {
					bufferTable.Select(view.Cursor())
					if view.Filtered() {
						foot.say("Filter removed from current column: %d rows match (%d filters active)", view.DataRows(), view.FilterCount())
					} else {
						foot.say("All filters cleared - showing all rows")
					}
				} else {
					foot.say("Current column has no filter - navigate to filtered column to remove")
				}
			}
			return nil
		}

		// s / S - sort by column, ascending or descending
		if event.Key() == tcell.KeyRune && (event.Rune() == 's' || event.Rune() == 'S') {
			_, column := bufferTable.GetSelection()
			foot.say("Sorting...")
			app.ForceDraw()
			view.SortBy(column, event.Rune() == 'S')
			foot.say("All Done")
		}

		// i - show stats info for current column
		if event.Key() == tcell.KeyRune && event.Rune() == 'i' {
			_, column := bufferTable.GetSelection()
			foot.say("Calculating statistics...")
			app.ForceDraw()

			// The values are those on screen, so a filter narrows the statistics.
			colType := view.ColType(column)
			showStatsDialog(summarise(view.ColumnValues(column), colType), view.ColumnName(column), colType)
			foot.say("All Done")
			return nil
		}

		// t - toggle/change column data type (t for type)
		if event.Key() == tcell.KeyRune && event.Rune() == 't' {
			_, column := bufferTable.GetSelection()

			// Cycle through types: Str -> Num -> Date -> Str
			next, filterRemoved := view.CycleColType(column)
			bufferTable.Select(view.Cursor()) // its row may have moved
			if filterRemoved {
				foot.say("No rows match as %s, so the filter was removed", type2name(next))
			}
		}

		// W - toggle text wrapping for current column (capital W for wrap)
		if event.Key() == tcell.KeyRune && event.Rune() == 'W' {
			_, column := bufferTable.GetSelection()

			if width, limited := view.ToggleWrap(column); limited {
				foot.say("Column width limited to %d chars", width)
			} else {
				foot.say("Column width limit removed")
			}

			// Redraw the table with updated wrapping
			return nil
		}

		// q - quit application
		if event.Key() == tcell.KeyRune && event.Rune() == 'q' {
			app.Stop()
			return nil
		}

		// ? - switch to help page
		if event.Key() == tcell.KeyRune && event.Rune() == '?' {
			showHelpDialog()
			return nil
		}

		app.ForceDraw()
		return event
	})
	// Add mouse handler for scrolling and clicking
	bufferTable.SetMouseCapture(func(action tview.MouseAction, event *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		// A second click soon after the first counts as a double one wherever it
		// is, and the table does not answer to those.
		if action == tview.MouseLeftDoubleClick {
			action = tview.MouseLeftClick
		}

		if action == tview.MouseLeftClick {
			foot.userActed()
			// tview takes a click below the rows, or beside the columns, as one on
			// row or column -1.
			if row, column := bufferTable.CellAt(event.Position()); row < 0 || column < 0 {
				return action, nil
			}
			userMovedCursor = true
		}

		// Handle mouse wheel scrolling
		switch action {
		case tview.MouseScrollUp:
			row, col := bufferTable.GetSelection()
			if row > 0 {
				bufferTable.Select(row-1, col)
			}
			return action, event
		case tview.MouseScrollDown:
			row, col := bufferTable.GetSelection()
			if row < visibleRows()-1 {
				bufferTable.Select(row+1, col)
			}
			return action, event
		}

		// Pass through other mouse events to default handler
		return action, event
	})

	//bufferTable quit event
	bufferTable.SetDoneFunc(func(key tcell.Key) {
		if key == tcell.KeyEscape {
			app.Stop()
		}
	})

	return nil
}

// showPatternError says in a form's title why its pattern cannot be used. The
// form stays open, so the pattern can be mended.
func showPatternError(form *tview.Form, err error) {
	form.SetTitle(" Invalid pattern: " + escapeMarkup(err.Error()) + " ").
		SetTitleColor(tcell.ColorRed)
}

// showHelpDialog displays the help content as a centered modal dialog
func showHelpDialog() {
	// Create help content text view
	helpText := tview.NewTextView().
		SetDynamicColors(true).
		SetText(getHelpContent()).
		SetTextAlign(tview.AlignLeft).
		SetWordWrap(true)

	// Make help text scrollable with modern styling
	helpText.SetScrollable(true)
	helpText.SetBorder(true)
	helpText.SetTitle(" ❓ Help - Press ? or q or Esc to close ")
	helpText.SetTitleAlign(tview.AlignCenter)
	helpText.SetBorderColor(tcell.NewRGBColor(150, 100, 255))
	helpText.SetBackgroundColor(tcell.NewRGBColor(10, 10, 20))

	// Handle key events to close dialog
	helpText.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape ||
			(event.Key() == tcell.KeyRune && (event.Rune() == '?' || event.Rune() == 'q')) {
			UI.RemovePage("helpDialog")
			app.SetFocus(bufferTable)
			return nil
		}
		// Allow j/k navigation in help
		if event.Key() == tcell.KeyRune && event.Rune() == 'j' {
			row, col := helpText.GetScrollOffset()
			helpText.ScrollTo(row+1, col)
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'k' {
			row, col := helpText.GetScrollOffset()
			if row > 0 {
				helpText.ScrollTo(row-1, col)
			}
			return nil
		}
		// gg - go to top
		if event.Key() == tcell.KeyRune && event.Rune() == 'g' {
			if pressedGTwice() {
				helpText.ScrollToBeginning()
			}
			return nil
		}
		// G - go to bottom
		if event.Key() == tcell.KeyRune && event.Rune() == 'G' {
			helpText.ScrollToEnd()
			return nil
		}
		// Ctrl-d/u for page scrolling
		if event.Key() == tcell.KeyCtrlD {
			row, col := helpText.GetScrollOffset()
			helpText.ScrollTo(row+10, col)
			return nil
		}
		if event.Key() == tcell.KeyCtrlU {
			row, col := helpText.GetScrollOffset()
			if row > 10 {
				helpText.ScrollTo(row-10, col)
			} else {
				helpText.ScrollTo(0, col)
			}
			return nil
		}
		return event
	})

	// Create a centered modal with the help text
	// Modal dimensions: 80% width, 85% height
	helpModal := tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(helpText, 0, 85, true).
			AddItem(nil, 0, 1, false), 0, 80, true).
		AddItem(nil, 0, 1, false)

	// Add and show the help dialog
	UI.AddPage("helpDialog", helpModal, true, true)
	app.SetFocus(helpText)
}

// panelHeight is the height the stats panel needs for its contents, bounded by
// the screen.
func panelHeight(s columnSummary) int {
	rows := len(s.table) + 2 // borders
	if plot := strings.Count(s.plot, "\n") + 3; plot > rows {
		rows = plot
	}

	// The height laid out for the pages is what there is to use.
	limit := 24
	if _, _, _, h := UI.GetRect(); h > 10 {
		limit = h - 6
	}
	if rows > limit {
		rows = limit
	}
	if rows < 8 {
		rows = 8
	}
	return rows
}

// showStatsDialog displays column statistics as a centered modal dialog
func showStatsDialog(summary columnSummary, columnName string, colType ColumnType) {
	// Create stats table
	statsTable := tview.NewTable()
	statsTable.SetSelectable(true, true)
	statsTable.SetBorders(false)
	statsTable.Select(0, 0)

	// Draw statistics
	drawStats(summary.table, statsTable)

	// Create border with title and modern styling
	statsTable.SetBorder(true)
	statsTable.SetBorderColor(tcell.NewRGBColor(100, 200, 255))

	typeName := type2name(colType)
	title := fmt.Sprintf(" 📊 Statistics: %s [%s] ", columnName, typeName)

	// Add filter indicator if data is filtered
	if view.Filtered() {
		title = fmt.Sprintf(" 📊 Statistics: %s [%s] (Filtered Data - %d filters active) ", columnName, typeName, view.FilterCount())
	}

	statsTable.SetTitle(escapeMarkup(title))
	statsTable.SetTitleAlign(tview.AlignCenter)

	// Create plot view
	plotView := tview.NewTextView().
		SetText(summary.plot).
		SetTextAlign(tview.AlignLeft)
	plotView.SetBorder(true)
	plotView.SetTitle(" 📈 Visual Distribution ")
	plotView.SetTitleAlign(tview.AlignCenter)
	plotView.SetBorderColor(tcell.NewRGBColor(255, 150, 50))

	// Create a flex layout with stats on left and plot on right
	statsContent := tview.NewFlex().
		SetDirection(tview.FlexColumn).
		AddItem(statsTable, 0, 1, true).
		AddItem(plotView, 0, 1, false)

	// Handle key events
	statsContent.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		// Escape or q - close dialog
		if event.Key() == tcell.KeyEscape || (event.Key() == tcell.KeyRune && event.Rune() == 'q') {
			UI.RemovePage("statsDialog")
			app.SetFocus(bufferTable)
			return nil
		}

		// gg - go to top
		if event.Key() == tcell.KeyRune && event.Rune() == 'g' {
			if pressedGTwice() {
				_, column := statsTable.GetSelection()
				statsTable.Select(0, column)
				statsTable.ScrollToBeginning()
			}
			return nil
		}

		// G - go to bottom
		if event.Key() == tcell.KeyRune && event.Rune() == 'G' {
			_, column := statsTable.GetSelection()
			statsTable.Select(statsTable.GetRowCount()-1, column)
			statsTable.ScrollToEnd()
			return nil
		}

		// j/k navigation
		if event.Key() == tcell.KeyRune && event.Rune() == 'j' {
			row, col := statsTable.GetSelection()
			if row < statsTable.GetRowCount()-1 {
				statsTable.Select(row+1, col)
			}
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'k' {
			row, col := statsTable.GetSelection()
			if row > 0 {
				statsTable.Select(row-1, col)
			}
			return nil
		}

		// Ctrl-d/u for page scrolling
		if event.Key() == tcell.KeyCtrlD {
			row, col := statsTable.GetSelection()
			newRow := row + 10
			if newRow >= statsTable.GetRowCount() {
				newRow = statsTable.GetRowCount() - 1
			}
			statsTable.Select(newRow, col)
			return nil
		}
		if event.Key() == tcell.KeyCtrlU {
			row, col := statsTable.GetSelection()
			newRow := row - 10
			if newRow < 0 {
				newRow = 0
			}
			statsTable.Select(newRow, col)
			return nil
		}

		return event
	})

	// Size the panel to what it actually holds. At a fixed 80% of the screen
	// a six-row summary left most of the box empty.
	statsModal := tview.NewFlex().
		AddItem(backdrop(), 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(backdrop(), 0, 1, false).
			AddItem(statsContent, panelHeight(summary), 0, true).
			AddItem(tview.NewTextView().
				SetText("Press q or Esc to close").
				SetTextAlign(tview.AlignCenter).
				SetTextColor(tcell.NewRGBColor(150, 150, 150)), 1, 0, false).
			AddItem(backdrop(), 0, 1, false), 0, 80, true).
		AddItem(backdrop(), 0, 1, false)

	// Nothing around the panel answers to keys, so a click there must not take
	// them.
	statsModal.SetMouseCapture(func(action tview.MouseAction, event *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		if !statsContent.InRect(event.Position()) {
			return action, nil
		}
		return action, event
	})

	// Add and show the stats dialog
	statsModal.SetFullScreen(true)
	UI.AddPage("statsDialog", statsModal, true, true)
	app.SetFocus(statsContent)
}
