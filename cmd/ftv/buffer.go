package main

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Buffer holds the table and owns every rule for reading or changing it
// safely. Callers do not need to know which operations are concurrent with a
// load: every exported operation takes the lock it needs, so the loader's
// workers and the UI goroutine can both hold a *Buffer.
type Buffer struct {
	sep          rune         // Column separator character
	cont         [][]string   // Table content (rows x columns)
	colType      []ColumnType // Column data types
	chosenType   map[int]bool // Columns whose type the user picked; detection leaves them
	rowLen       int          // Number of rows
	colLen       int          // Number of columns
	rowFreeze    int          // Number of frozen header rows (0 or 1)
	colFreeze    int          // Number of frozen columns (0 or 1)
	selectedCell [][]int      // Selected cell coordinates
	pad          string       // Fills the cells a short row lacks; "" leaves it short
	mu           sync.RWMutex // Guards every field above
}

const (
	// Pre-allocated capacity for rows (optimized for large files)
	defaultRowCapacity = 10000

	// detectSampleSize is how many cells autoDetectColumnType inspects before
	// deciding a column's type.
	detectSampleSize = 100

	// detectThreshold is the share of non-missing values that must satisfy a
	// type for the column to be given that type.
	detectThreshold = 0.90
)

// createNewBuffer initializes and returns a new empty Buffer
func createNewBuffer() *Buffer {
	return &Buffer{
		sep:          0,
		cont:         [][]string{},
		colType:      []ColumnType{},
		rowLen:       0,
		colLen:       0,
		rowFreeze:    1,
		colFreeze:    1,
		selectedCell: [][]int{},
		pad:          "NaN",
	}
}

// createNewBufferWithData creates a Buffer from existing data.
func createNewBufferWithData(ss [][]string, strict bool) (*Buffer, error) {
	buf := createNewBuffer()
	for _, s := range ss {
		if err := buf.contAppendSli(s, strict); err != nil {
			return nil, err
		}
	}
	return buf, nil
}

// contAppendSli appends a row to the buffer
// strict: if true, enforces consistent column count
func (b *Buffer) contAppendSli(s []string, strict bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.appendRowUnsafe(s, strict)
}

// appendRows appends several rows under a single lock. A load parses in
// batches, so taking the lock once per batch instead of once per row removes
// almost all of a load's lock traffic — and with it the contention that kept
// the UI from painting while rows streamed in.
func (b *Buffer) appendRows(rows [][]string, strict bool) error {
	if len(rows) == 0 {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	for _, row := range rows {
		if err := b.appendRowUnsafe(row, strict); err != nil {
			return err
		}
	}
	return nil
}

// appendRowUnsafe appends one row. The caller holds the write lock.
func (b *Buffer) appendRowUnsafe(s []string, strict bool) error {
	// Initialize on first row
	if b.rowLen == 0 {
		b.colLen = len(s)
		b.colType = make([]ColumnType, b.colLen+1)
		// Pre-allocate capacity to reduce reallocations
		if cap(b.cont) == 0 {
			b.cont = make([][]string, 0, defaultRowCapacity)
		}
	}

	// Strict mode: enforce column count
	if strict && len(s) != b.colLen {
		return fmt.Errorf("row %d has a different number of columns: %d, not %d", b.rowLen+1, len(s), b.colLen)
	}

	if len(s) > b.colLen {
		b.resizeColUnsafe(len(s))
	}
	b.cont = append(b.cont, b.padRow(s))
	b.rowLen++

	return nil
}

// padRow fills a short row out to the table's width. A missing cell already
// reads as blank, so blank padding would only cost memory: one value in a
// sheet's last column would make every other row 16,384 cells wide.
func (b *Buffer) padRow(row []string) []string {
	if b.pad == "" {
		return row
	}
	row = row[:len(row):len(row)]
	for len(row) < b.colLen {
		row = append(row, b.pad)
	}
	return row
}

// cellAt returns one cell of a row, which is blank past the row's end.
func cellAt(row []string, col int) string {
	if col < len(row) {
		return row[col]
	}
	return ""
}

// resizeColUnsafe adjusts the number of columns (must be called with lock held)
// Fills missing columns with the buffer's pad value
func (b *Buffer) resizeColUnsafe(n int) {
	if n <= b.colLen {
		return
	}
	b.colLen = n

	for ii := range b.cont {
		b.cont[ii] = b.padRow(b.cont[ii])
	}

	// Keep the type slice as wide as the table, so a later, wider row can
	// never put a column index out of range.
	for len(b.colType) < b.colLen+1 {
		b.colType = append(b.colType, colTypeStr)
	}
}

// resizeCol adjusts the number of columns (thread-safe)
func (b *Buffer) resizeCol(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resizeColUnsafe(n)
}

// reserveRows grows the row index's capacity to hold n rows. Appending a
// million rows otherwise reallocates and copies the index a few dozen times,
// which dominated a large load's allocation profile.
func (b *Buffer) reserveRows(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if n <= cap(b.cont) {
		return
	}
	grown := make([][]string, len(b.cont), n)
	copy(grown, b.cont)
	b.cont = grown
}

// SortBy orders the buffer's data rows by one column, using that column's own
// type to decide what order means. Callers pick a column and a direction; the
// buffer picks the comparison, so nothing outside has to switch on type.
func (b *Buffer) SortBy(colIndex int, desc bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if colIndex < 0 || colIndex >= b.colLen {
		return
	}

	rows := b.cont
	if b.rowFreeze > 0 && len(rows) >= b.rowFreeze {
		rows = rows[b.rowFreeze:]
	}
	if len(rows) < 2 {
		return
	}

	colType := colTypeStr
	if colIndex < len(b.colType) {
		colType = b.colType[colIndex]
	}
	parse := columnTypes[colType].parse
	if parse == nil && allClockTimes(rows, colIndex) {
		parse = parseClock
	}

	// A type with no parser orders lexically on the raw cell.
	if parse == nil {
		sort.SliceStable(rows, func(i, j int) bool {
			if desc {
				return cellAt(rows[i], colIndex) > cellAt(rows[j], colIndex)
			}
			return cellAt(rows[i], colIndex) < cellAt(rows[j], colIndex)
		})
		return
	}

	// Parse each cell once rather than on every comparison. One that is missing
	// or cannot be read has no place among the others, so it goes after them,
	// whichever way they are ordered.
	type keyedRow struct {
		row []string
		key float64
	}
	pairs := make([]keyedRow, 0, len(rows))
	var last [][]string
	for _, row := range rows {
		if key, ok := parse(cellAt(row, colIndex)); ok {
			pairs = append(pairs, keyedRow{row: row, key: key})
		} else {
			last = append(last, row)
		}
	}

	sort.SliceStable(pairs, func(i, j int) bool {
		if desc {
			return pairs[i].key > pairs[j].key
		}
		return pairs[i].key < pairs[j].key
	})

	for i := range pairs {
		rows[i] = pairs[i].row
	}
	copy(rows[len(pairs):], last)
}

// allClockTimes reports whether a column holds clock times and nothing else.
// They are text, but text order puts 160:00:00 before 96:30:00.
func allClockTimes(rows [][]string, col int) bool {
	found := false
	for _, row := range rows {
		value := cellAt(row, col)
		if isMissing(value) {
			continue
		}
		if _, ok := parseClock(value); !ok {
			return false
		}
		found = true
	}
	return found
}

// dims returns how many rows, the header included, and columns there are.
func (b *Buffer) dims() (rows, cols int) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.rowLen, b.colLen
}

// freeze returns how many rows and columns stay in place while scrolling.
func (b *Buffer) freeze() (rows, cols int) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.rowFreeze, b.colFreeze
}

func (b *Buffer) setFreeze(rows, cols int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rowFreeze, b.colFreeze = rows, cols
}

// withRows runs f on the rows, the header included, while no load or sort can
// change them. f must not call back into the buffer.
func (b *Buffer) withRows(f func(rows [][]string)) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	f(b.cont)
}

// setColType sets the ith column's data type, unless the user has picked one.
// How a date the user picked is read can still be settled by later rows.
func (b *Buffer) setColType(i int, t ColumnType) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if i < 0 || i >= len(b.colType) {
		return
	}
	if b.chosenType[i] && type2name(t) != type2name(b.colType[i]) {
		return
	}
	b.colType[i] = t
}

// chooseColType sets the type the user picked, which detection must not undo.
func (b *Buffer) chooseColType(i int, t ColumnType) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if i < 0 || i >= len(b.colType) {
		return
	}
	if t == colTypeDate {
		t = b.dateType(i)
	}
	b.colType[i] = t
	if b.chosenType == nil {
		b.chosenType = map[int]bool{}
	}
	b.chosenType[i] = true
}

// getColType returns the ith column's data type.
func (b *Buffer) getColType(i int) ColumnType {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if i < 0 || i >= len(b.colType) {
		return colTypeStr
	}
	return b.colType[i]
}

// autoDetectColumnType decides a column's type by sampling its values. It asks
// each candidate type's own parser, so detection can never disagree with the
// ordering that parser produces.
func (b *Buffer) autoDetectColumnType(colIndex int) ColumnType {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if colIndex < 0 || colIndex >= b.colLen {
		return colTypeStr
	}

	startRow := b.rowFreeze
	endRow := b.rowLen
	sampleRows := []int{}

	if endRow-startRow > detectSampleSize {
		// Sample first 50 rows
		for i := startRow; i < startRow+50 && i < endRow; i++ {
			sampleRows = append(sampleRows, i)
		}
		// Sample middle 25 rows
		midPoint := (startRow + endRow) / 2
		for i := midPoint; i < midPoint+25 && i < endRow; i++ {
			sampleRows = append(sampleRows, i)
		}
		// Sample last 25 rows
		for i := endRow - 25; i < endRow; i++ {
			if i > startRow {
				sampleRows = append(sampleRows, i)
			}
		}
	} else {
		// For small datasets, check all rows
		for i := startRow; i < endRow; i++ {
			sampleRows = append(sampleRows, i)
		}
	}

	counts := make(map[ColumnType]int, len(detectionOrder))
	totalCount := 0

	for _, rowIdx := range sampleRows {
		if rowIdx >= b.rowLen {
			continue
		}

		value := strings.TrimSpace(cellAt(b.cont[rowIdx], colIndex))
		if isMissing(value) {
			continue
		}
		totalCount++

		// detectionOrder is most specific first, so the first type that
		// accepts the value is the one it counts for.
		for _, candidate := range detectionOrder {
			if _, ok := columnTypes[candidate].parse(value); ok {
				counts[candidate]++
				break
			}
		}
	}

	if totalCount == 0 {
		return colTypeStr
	}

	threshold := float64(totalCount) * detectThreshold
	for _, candidate := range detectionOrder {
		if float64(counts[candidate]) >= threshold {
			if candidate == colTypeDate {
				return b.dateType(colIndex)
			}
			return candidate
		}
	}

	return colTypeStr
}

// dateType tells whether a column of dates puts the day or the month first. A
// date such as 03/04/2024 fits both, so the first one in the column that fits
// only one of them settles it for all. The caller holds the lock.
func (b *Buffer) dateType(col int) ColumnType {
	for _, row := range b.cont[min(b.rowFreeze, len(b.cont)):] {
		value := strings.TrimSpace(cellAt(row, col))
		slashed := len(value) == len("02/01/2006") && value[2] == '/' && value[5] == '/'
		if slashed && value[:2] <= "12" && value[3:5] <= "12" || !isDateValue(value) {
			continue // fits both, or is a placeholder such as 99/99/9999
		}
		if slashed && value[:2] > "12" {
			return colTypeDayFirst
		}
		break // the month first, or written some other way, which leaves no doubt
	}
	return colTypeDate
}

// detectAllColumnTypes automatically detects types for all columns.
func (b *Buffer) detectAllColumnTypes() {
	b.mu.RLock()
	colLen := b.colLen
	b.mu.RUnlock()

	for i := 0; i < colLen; i++ {
		b.setColType(i, b.autoDetectColumnType(i))
	}
}

// selectBySearch records every cell holding exactly s.
func (b *Buffer) selectBySearch(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for ii, i := range b.cont {
		for ji, j := range i {
			if s == j {
				b.selectedCell = append(b.selectedCell, []int{ii, ji})
			}
		}
	}
}
