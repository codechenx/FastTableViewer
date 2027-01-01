package main

import (
	"slices"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// The table's palette. Kept together so the whole surface can be retuned in
// one place rather than by hunting literals through the painting code.
var (
	cellTextColor         = tcell.NewRGBColor(220, 226, 235)
	headerTextColor       = tcell.NewRGBColor(226, 238, 255)
	headerBackColor       = tcell.NewRGBColor(28, 52, 94)
	stripeBackColor       = tcell.NewRGBColor(24, 28, 36)
	rowLabelColor         = tcell.NewRGBColor(236, 206, 140)
	filterMarkColor       = tcell.NewRGBColor(236, 148, 56)
	matchBackColor        = tcell.NewRGBColor(0, 170, 205)
	otherMatchColor       = tcell.NewRGBColor(86, 92, 132)
	selectedCellBackColor = tcell.NewRGBColor(80, 120, 160)
)

// bufferContent presents the view's buffer to tview on demand: tview asks for
// the cells it is about to paint, and only those are built.
//
// The table used to be materialised in full, one tview.TableCell per cell of
// the file. That cost time and memory proportional to the whole file rather
// than to the window on screen — around 1.7KB per row, so a 48MB file needed
// roughly 2GB and a third of a second for every repaint — and it had to be
// rebuilt each time rows arrived during a load. Serving cells on demand makes
// both costs proportional to the visible area instead.
type bufferContent struct {
	tview.TableContentReadOnly

	// cutColumn is the column that the edge of the window cuts, if cut is set.
	cut       bool
	cutColumn int
}

// GetRowCount returns the number of rows currently in the buffer, which grows
// while a load is in flight.
func (bufferContent) GetRowCount() int {
	rows, _ := view.Dims()
	return rows
}

// GetColumnCount returns how many columns are shown.
func (bufferContent) GetColumnCount() int {
	_, cols := view.Dims()
	return cols
}

// filterMark goes before the name of a column with a filter.
const filterMark = "▼ "

// columnWidth returns the width a column asks for, and its share of whatever is
// left over. A limit set with 'W' holds back a column that would take a share.
func columnWidth(column int) (width, expand int) {
	layout := view.Layout(column)
	width, expand = layout.width, layout.expand
	if limit, limited := view.ColumnWidth(column); limited && expand > 0 {
		width, expand = limit, 0
	}
	if _, filtered := view.FilterAt(column); filtered {
		width += cellWidth(filterMark)
	}
	return width, expand
}

// paintedWidth returns the width to cut a column's text at. tview hands out the
// space left over without saying how much, so a column that takes a share has
// to work it out, or its text would stop short of the room it is given.
func paintedWidth(column int) (width, expand int) {
	width, expand = columnWidth(column)
	if expand == 0 {
		return width, 0
	}
	_, _, room, _ := bufferTable.GetInnerRect()
	room++ // no separator follows the last column
	shares := 0
	for other := range visibleCols() {
		otherWidth, otherExpand := columnWidth(other)
		shares += otherExpand
		if room -= otherWidth + 3; room <= 0 { // its padding and separator
			return width, expand
		}
	}
	return width + room*expand/shares, expand
}

// dataTable paints the table, and again if that showed something to put right.
// Only then is it known which rows and columns fit.
type dataTable struct{ *tview.Table }

func (t dataTable) Draw(screen tcell.Screen) {
	frozenRows, frozenCols := view.Freeze()
	paint := func(content bufferContent) (rows, cols []int) {
		t.SetFixed(frozenRows, frozenCols)
		// A table looks after its cursor only on the paint that follows a move.
		// On the next one, or in a smaller window, it could be cut or gone.
		t.Select(view.Cursor())
		t.SetOffset(t.GetOffset()) // stops it following its end
		t.SetContent(content)
		t.Table.Draw(screen)
		return t.painted()
	}

	rows, cols := paint(bufferContent{})
	if view.Widen(rows, cols) {
		rows, cols = paint(bufferContent{})
	}
	if _, cursor := view.Cursor(); len(cols) > 0 && !slices.Contains(cols, cursor) {
		frozenCols = 0 // the frozen column fills the window by itself
		rows, cols = paint(bufferContent{})
	}
	if len(cols) > 0 && t.isCut(rows, cols[len(cols)-1]) {
		paint(bufferContent{cut: true, cutColumn: cols[len(cols)-1]})
	}
}

// Focus hands the keys to the table itself.
func (t dataTable) Focus(delegate func(p tview.Primitive)) { delegate(t.Table) }

// painted returns the rows and columns that are on screen.
func (t dataTable) painted() (rows, cols []int) {
	x, y, width, height := t.GetInnerRect()
	for i := range height {
		if row, _ := t.CellAt(x, y+i); row >= 0 {
			rows = append(rows, row)
		}
	}
	for i := range width {
		if _, col := t.CellAt(x+i, y); col >= 0 && !slices.Contains(cols, col) {
			cols = append(cols, col)
		}
	}
	return rows, cols
}

// isCut reports whether the window ends before the last column on screen does.
func (t dataTable) isCut(rows []int, last int) bool {
	x, y, width, _ := t.GetInnerRect()
	room := 0
	for i := range width {
		if _, col := t.CellAt(x+i, y); col == last {
			room++
		}
	}
	return slices.ContainsFunc(rows, func(row int) bool {
		return tview.TaggedStringWidth(t.GetCell(row, last).Text) > room
	})
}

// GetCell builds the cell at one position, styled for the header, the frozen
// column, any filter on the column and the current search match.
func (c bufferContent) GetCell(row, column int) *tview.TableCell {
	cellText, ok := view.Cell(row, column)
	if !ok {
		return tview.NewTableCell("")
	}
	rowFreeze, colFreeze := view.Freeze()

	cellText = oneLine(cellText)
	// What aligns right loses its start where the window cuts it, and a number
	// without that is another number.
	isCut := c.cut && column == c.cutColumn
	rightAlign := view.Layout(column).rightAlign && !isCut

	color := cellTextColor
	backgroundColor := tcell.ColorDefault
	attributes := tcell.AttrNone
	alignment := tview.AlignLeft
	if rightAlign {
		alignment = tview.AlignRight
	}

	// Check if this is a header row/column (frozen area)
	isHeaderRow := row < rowFreeze && args.Header != -1 && args.Header != 2
	isHeaderCol := column < colFreeze

	// Modern header styling with rich visual design
	switch {
	case isHeaderRow:
		// The header takes the column's own alignment, so a numeric heading
		// sits over its digits instead of floating in the middle of the field.
		color = headerTextColor
		backgroundColor = headerBackColor
		attributes = tcell.AttrBold

		if _, hasFilter := view.FilterAt(column); hasFilter {
			cellText = filterMark + cellText
			backgroundColor = filterMarkColor
			color = tcell.ColorBlack
		}

	default:
		// Zebra striping: alternate data rows carry a slightly lifted
		// background, which is what makes a wide row easy to follow across.
		if (row-rowFreeze)%2 == 1 {
			backgroundColor = stripeBackColor
		}
		if isHeaderCol {
			// The frozen column reads as a row label: lifted, not shouting.
			color = rowLabelColor
		}
	}

	// Modern search match highlighting (overrides header styling)
	if isSearchMatch, isCurrentMatch := view.MatchAt(row, column); isSearchMatch {
		if isCurrentMatch {
			backgroundColor = matchBackColor
			color = tcell.ColorBlack
			attributes = tcell.AttrBold
		} else {
			backgroundColor = otherMatchColor
			color = tcell.ColorWhite
			attributes = tcell.AttrNone
		}
	}

	// A space either side keeps values off the column separators. Without it
	// the tightened columns read as one run of characters.
	width, expand := paintedWidth(column)
	cellText = " " + truncateText(cellText, width)
	if !isCut { // there the blank would cost the last character its place
		cellText += " "
	}

	return tview.NewTableCell(escapeMarkup(cellText)).
		SetTextColor(color).
		SetBackgroundColor(backgroundColor).
		SetAttributes(attributes).
		SetAlign(alignment).
		SetExpansion(expand).
		SetMaxWidth(width + 2)
}
