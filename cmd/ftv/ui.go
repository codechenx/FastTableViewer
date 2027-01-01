package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// Footer palette. One set of colours, used by the single footer renderer, so
// the loading status and the post-load status cannot drift apart.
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
)

// spinnerFrames animates the indeterminate case, where no total is knowable.
var spinnerFrames = []rune{'⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'}

// drawFooter repaints the filter strip and the footer. It is the only place
// either is rendered: the loading path used to rebuild the footer itself, in a
// different palette and without the filter strip.
func drawFooter(left, centre, right string) {
	if mainPage == nil {
		return
	}
	statusMessage = centre

	mainPage.Clear()
	_, column := view.Cursor()
	if strip := buildFilterInfoStr(column); strip != "" {
		mainPage.AddText(escapeMarkup(strip), true, tview.AlignCenter, filterStripColor)
	}
	if footerNotice != "" {
		_, _, width, _ := mainPage.GetInnerRect()
		lines := tview.WordWrap(escapeMarkup(footerNotice), width)
		lines = lines[:min(len(lines), noticeMaxLines)]
		for _, line := range slices.Backward(lines) { // the frame stacks them upwards
			mainPage.AddText(line, false, tview.AlignLeft, footerLeftColor)
		}
		return
	}
	mainPage.AddText(escapeMarkup(left), false, tview.AlignLeft, footerLeftColor).
		AddText(escapeMarkup(centre), false, tview.AlignCenter, footerCentreColor).
		AddText(escapeMarkup(right), false, tview.AlignRight, footerRightColor)
}

// showNotice gives the whole footer to a message that must be read. It stays
// until a key or a click, whatever else repaints the footer meanwhile.
func showNotice(text string) {
	footerNotice = text
	updateFooterWithStatus(statusMessage)
}

// clearNotice gives the footer back.
func clearNotice() {
	if footerNotice != "" {
		showNotice("")
	}
}

// buildLoadingStatus renders load progress for the footer. A source whose size
// is known gets a determinate bar; a stream or a compressed file, whose total
// cannot be known ahead of time, gets a spinner and a row tally.
func buildLoadingStatus(rows int, loaded, total int64, tick int) string {
	if total <= 0 {
		frame := spinnerFrames[(tick/spinnerTicksPerFrame)%len(spinnerFrames)]
		return fmt.Sprintf("%c  Loading  %s rows", frame, formatCount(rows))
	}

	percent := float64(loaded) * 100 / float64(total)
	if percent > 100 {
		percent = 100
	}
	return fmt.Sprintf("%s %5.1f%%  %s rows",
		progressBar(percent, progressBarWidth), percent, formatCount(rows))
}

// backdropColor dims whatever a dialog is covering.
var backdropColor = tcell.NewRGBColor(12, 14, 18)

// backdrop returns a spacer that actually paints. A nil Flex item is skipped
// entirely, which is why the table showed through around a panel.
func backdrop() *tview.Box {
	return tview.NewBox().SetBackgroundColor(backdropColor)
}

// buildFileInfoStr names the source and its shape, so the size of what is
// loaded is visible without opening the stats panel.
func buildFileInfoStr() string {
	return fmt.Sprintf("%s  %s×%d  ·  %d hidden  ·  c columns  ·  ? help",
		filepath.Base(args.FileName), formatCount(view.DataRows()), visibleCols(), view.HiddenColumns())
}

// visibleRows and visibleCols are the bounds navigation clamps against.
func visibleRows() int { rows, _ := view.Dims(); return rows }
func visibleCols() int { _, cols := view.Dims(); return cols }

// waitingForColumns is said while every column asked for is still to come.
const waitingForColumns = "Waiting for selected columns"

// buildCursorPosStr names where the cursor is and what it is sitting in. The
// old readout was "Column Type: Str  |  0,0": a bare pair of indices with no
// totals to measure them against, and no name for the column they referred to.
func buildCursorPosStr(row, column int) string {
	rows, cols := view.Dims()
	if rows == 0 {
		return "" // an empty sheet, or one whose rows are still to come
	}
	if column >= cols {
		return waitingForColumns
	}
	rowFreeze, _ := view.Freeze()

	// Report the position within the data, counting from one.
	dataRow := row - rowFreeze + 1
	dataRows := rows - rowFreeze

	where := fmt.Sprintf("r%s/%s  c%d/%d", formatCount(dataRow), formatCount(dataRows), column+1, cols)
	if dataRow < 1 {
		where = fmt.Sprintf("header  c%d/%d", column+1, cols)
	}

	return fmt.Sprintf("%s · %s   %s  ", view.ColumnName(column), type2name(view.ColType(column)), where)
}

// buildFilterInfoStr builds the filter information string for the top strip
// Shows all active filters or current column filter when cursor is on a filtered column
func buildFilterInfoStr(currentColumn int) string {
	if !view.Filtered() {
		return "" // No filter active
	}

	// Check if current column has a filter
	if opts, hasFilter := view.FilterAt(currentColumn); hasFilter {
		return fmt.Sprintf("🔎 Filter Active: [%s] %s \"%s\"  |  %d filters total  |  Press 'r' to remove this filter",
			view.ColumnName(currentColumn), opts.Operator, opts.Query, view.FilterCount())
	}

	// Show summary if cursor is not on a filtered column
	return fmt.Sprintf("🔎 %d filters active  |  Navigate to filtered column and press 'r' to remove", view.FilterCount())
}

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
func drawStats(s statsSummary, t *tview.Table) {
	t.Clear()
	summaryData := s.getSummaryData()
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
	rowFreeze, colFreeze := view.Freeze()
	bufferTable.SetFixed(rowFreeze, colFreeze)
	bufferTable.Select(0, 0)
	bufferTable.SetSelectedStyle(tcell.Style{}.
		Foreground(tcell.ColorWhite).
		Background(selectedCellBackColor).
		Attributes(tcell.AttrBold))

	//main page init with modern styling
	cursorPosStr = buildCursorPosStr(0, 0) //footer right
	if statusMessage == "" {
		statusMessage = "All Done"
		if visibleRows() == 0 {
			statusMessage = emptySheetStatus
		}
	}
	fileNameStr = buildFileInfoStr() //footer left

	var body tview.Primitive = bufferTable
	if len(sheets.list) > 1 {
		body = tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(bufferTable, 0, 1, true).
			AddItem(newSheetStrip(), 1, 0, false)
	}
	mainPage = tview.NewFrame(body).
		SetBorders(0, 0, 0, 0, 0, 0)
	drawFooter(fileNameStr, statusMessage, cursorPosStr)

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
		cursorPosStr = buildCursorPosStr(row, column)

		// Rebuild the page with filter strip based on current column
		drawFooter(fileNameStr, statusMessage, cursorPosStr)
	})

	//bufferTable HotKey Event
	bufferTable.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		clearNotice()
		if handleSheetKey(event) {
			return nil
		}
		if works, why := keyWorksNow(event); !works {
			if why != "" {
				drawFooter(fileNameStr, why, cursorPosStr)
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
				bufferTable.Select(0, 0)
				bufferTable.ScrollToBeginning()
			}
			return nil
		}

		// G - go to last row
		if event.Key() == tcell.KeyRune && event.Rune() == 'G' {
			_, col := bufferTable.GetSelection()
			bufferTable.Select(visibleRows()-1, col)
			bufferTable.ScrollToEnd()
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
						drawFooter(fileNameStr,
							fmt.Sprintf("Found %d %s (1/%d)", found, searchMode, found),
							cursorPosStr)
					} else {
						drawFooter(fileNameStr, "No matches found", cursorPosStr)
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
					if itemIndex, _ := form.GetFocusedItemIndex(); itemIndex >= 0 {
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
				drawFooter(fileNameStr,
					fmt.Sprintf("Match %d/%d", view.MatchIndex(), view.MatchCount()),
					cursorPosStr)
			} else if view.Searching() {
				drawFooter(fileNameStr, "No search results. Press / to search", cursorPosStr)
			}
			return nil
		}

		// Navigate to previous search result
		if event.Key() == tcell.KeyRune && event.Rune() == 'N' {
			if match, ok := view.PrevMatch(); ok {
				bufferTable.Select(match.Row, match.Col)
				drawFooter(fileNameStr,
					fmt.Sprintf("Match %d/%d", view.MatchIndex(), view.MatchCount()),
					cursorPosStr)
			} else if view.Searching() {
				drawFooter(fileNameStr, "No search results. Press / to search", cursorPosStr)
			}
			return nil
		}

		// Escape - clear search highlighting
		if event.Key() == tcell.KeyEscape {
			if view.Searching() {
				view.ClearSearch()
				drawFooter(fileNameStr, "Search cleared", cursorPosStr)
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
					drawFooter(fileNameStr, "Filtering...", cursorPosStr)
					app.ForceDraw()

					rows, kept, err := view.ApplyFilter(column, FilterOptions{
						Query:         query,
						Operator:      operator,
						CaseSensitive: caseSensitive,
					})
					if err != nil {
						drawFooter(fileNameStr, "The filter was not applied", cursorPosStr)
						showPatternError(filterForm, err)
						return
					}
					if kept {
						bufferTable.Select(0, column) // Stay at same column, go to first row
					}
					switch {
					case !kept:
						drawFooter(fileNameStr, "No rows match filters", cursorPosStr)
					case rows == 0:
						drawFooter(fileNameStr,
							fmt.Sprintf("No matches yet (%d filters active, r to reset)", view.FilterCount()),
							cursorPosStr)
					default:
						drawFooter(fileNameStr,
							fmt.Sprintf("Filtered: %d rows match (%d filters active, r to reset)", rows, view.FilterCount()),
							cursorPosStr)
					}
				} else if view.ClearFilter(column) {
					// An empty query removes this column's filter.
					bufferTable.Select(0, column) // Stay at same column
					if view.Filtered() {
						drawFooter(fileNameStr,
							fmt.Sprintf("Filter removed: %d rows match (%d filters active)", view.DataRows(), view.FilterCount()),
							cursorPosStr)
					} else {
						drawFooter(fileNameStr, "All filters cleared - showing all rows", cursorPosStr)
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
					// If the dropdown has focus, let it handle the Enter key.
					if itemIndex, _ := filterForm.GetFocusedItemIndex(); itemIndex >= 0 {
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
						drawFooter(fileNameStr,
							fmt.Sprintf("Filter removed from current column: %d rows match (%d filters active)", view.DataRows(), view.FilterCount()),
							cursorPosStr)
					} else {
						drawFooter(fileNameStr, "All filters cleared - showing all rows", cursorPosStr)
					}
				} else {
					drawFooter(fileNameStr, "Current column has no filter - navigate to filtered column to remove", cursorPosStr)
				}
			}
			return nil
		}

		// s / S - sort by column, ascending or descending
		if event.Key() == tcell.KeyRune && (event.Rune() == 's' || event.Rune() == 'S') {
			_, column := bufferTable.GetSelection()
			drawFooter(fileNameStr, "Sorting...", cursorPosStr)
			app.ForceDraw()
			view.SortBy(column, event.Rune() == 'S')
			drawFooter(fileNameStr, "All Done", cursorPosStr)
		}

		// i - show stats info for current column
		if event.Key() == tcell.KeyRune && event.Rune() == 'i' {
			_, column := bufferTable.GetSelection()
			drawFooter(fileNameStr, "Calculating statistics...", cursorPosStr)
			app.ForceDraw()

			// The values are those on screen, so a filter narrows the statistics.
			var statsS statsSummary
			summaryArray := view.ColumnValues(column)
			columnName := view.ColumnName(column)
			colType := view.ColType(column)

			// Determine statistics type
			if colType == colTypeFloat {
				statsS = &ContinuousStats{}
			} else {
				statsS = &DiscreteStats{}
			}
			statsS.summary(summaryArray)

			// Show statistics as a modal dialog with filter indication
			showStatsDialog(statsS, columnName, colType)
			drawFooter(fileNameStr, "All Done", cursorPosStr)
			return nil
		}

		// t - toggle/change column data type (t for type)
		if event.Key() == tcell.KeyRune && event.Rune() == 't' {
			_, column := bufferTable.GetSelection()

			// Cycle through types: Str -> Num -> Date -> Str
			next, filterRemoved := view.CycleColType(column)
			bufferTable.Select(view.Cursor()) // its row may have moved; repaints the footer
			if filterRemoved {
				drawFooter(fileNameStr,
					fmt.Sprintf("No rows match as %s, so the filter was removed", type2name(next)),
					cursorPosStr)
			}
		}

		// W - toggle text wrapping for current column (capital W for wrap)
		if event.Key() == tcell.KeyRune && event.Rune() == 'W' {
			_, column := bufferTable.GetSelection()

			if width, limited := view.ToggleWrap(column); limited {
				drawFooter(fileNameStr, fmt.Sprintf("Column width limited to %d chars", width), cursorPosStr)
			} else {
				drawFooter(fileNameStr, "Column width limit removed", cursorPosStr)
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
		// Mark that user has interacted via mouse
		if action == tview.MouseLeftClick {
			userMovedCursor = true
			clearNotice()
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
func panelHeight(s statsSummary) int {
	rows := len(s.getSummaryData()) + 2 // borders
	if plot := strings.Count(s.getPlot(), "\n") + 3; plot > rows {
		rows = plot
	}

	// The frame's laid-out rect is the usable height; it is set once drawUI has
	// run, which is always the case by the time a panel opens.
	limit := 24
	if mainPage != nil {
		if _, _, _, h := mainPage.GetRect(); h > 10 {
			limit = h - 6
		}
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
func showStatsDialog(statsS statsSummary, columnName string, colType ColumnType) {
	// Create stats table
	statsTable := tview.NewTable()
	statsTable.SetSelectable(true, true)
	statsTable.SetBorders(false)
	statsTable.Select(0, 0)

	// Draw statistics
	drawStats(statsS, statsTable)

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
		SetText(statsS.getPlot()).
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
			AddItem(statsContent, panelHeight(statsS), 0, true).
			AddItem(tview.NewTextView().
				SetText("Press q or Esc to close").
				SetTextAlign(tview.AlignCenter).
				SetTextColor(tcell.NewRGBColor(150, 150, 150)), 1, 0, false).
			AddItem(backdrop(), 0, 1, false), 0, 80, true).
		AddItem(backdrop(), 0, 1, false)

	// Add and show the stats dialog
	statsModal.SetFullScreen(true)
	UI.AddPage("statsDialog", statsModal, true, true)
	app.SetFocus(statsContent)
}
