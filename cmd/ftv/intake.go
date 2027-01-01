package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Source is where rows come from. A text file, a pipe and a workbook's sheet are
// the adapters that satisfy it, and tests supply another, an in-memory reader.
type Source struct {
	// Name is shown in the footer and supplies the .csv / .tsv separator hint.
	// Empty for a stream.
	Name string

	Reader io.Reader

	// Cells, when set, supplies rows already split into cells, as a workbook
	// does, and Reader is unused. It returns the next row and the bytes
	// consumed so far, then io.EOF. A blank row has no cells.
	Cells func() (row []string, consumed int64, err error)

	// Size is the total byte count when it is known, 0 for a stream.
	Size int64

	// Close releases the source. nil when there is nothing to release.
	Close func() error
}

// IntakeConfig is an immutable snapshot of the rules for one load. Intake
// never writes to it, so loading the same source twice gives the same result
// twice.
type IntakeConfig struct {
	Sep        rune     // 0 means detect
	SkipPrefix []string // drop lines starting with any of these
	SkipLines  int      // drop this many leading lines
	MaxLines   int      // stop after this many rows, 0 for no limit
	ShowCols   []int    // 1-based columns to keep, empty for all
	HideCols   []int    // 1-based columns to drop, empty for none
	Strict     bool     // fail on a row with the wrong column count
}

const (
	// intakeDetectLines is how many lines are buffered to detect a separator.
	intakeDetectLines = 10

	// intakeBatchSize is how many lines are parsed in parallel at a time.
	// Batching keeps parsing concurrent while appending stays in input order.
	intakeBatchSize = 2048

	// intakeMaxWorkers caps the parse fan-out.
	intakeMaxWorkers = 8

	// intakeScanBuffer raises the scanner's line limit from the 64KB default.
	// It also bounds a row that spans lines, and so how far a quote that is
	// never closed is followed.
	intakeScanBuffer = 1024 * 1024

	// intakeMaxReserveRows bounds the row index reserved up front, so a badly
	// estimated row count cannot commit an unreasonable amount of memory.
	intakeMaxReserveRows = 8 << 20

	// intakeReportInterval reports progress on a clock as well as per N rows.
	// A row count alone goes silent on a slow source — a pipe delivering fewer
	// rows than the row interval never reports at all — which is precisely
	// when a caller most wants to show that work is happening.
	intakeReportInterval = 100 * time.Millisecond
)

// Intake loads one Source into one Buffer. Progressive rendering is the
// OnProgress callback, not a second implementation: a caller that wants to
// render while loading runs Into in a goroutine and refreshes from the
// callback, and a caller that does not simply leaves it nil.
type Intake struct {
	Source Source
	Config IntakeConfig

	// OnProgress, when set, is called from the loading goroutine every
	// ProgressEvery rows with the rows appended so far and the bytes consumed.
	OnProgress func(rows int, loaded, total int64)

	// ProgressEvery is the row interval between OnProgress calls. Zero uses a
	// sensible default.
	ProgressEvery int
}

// Into loads the source into b. It closes the source before returning.
func (in Intake) Into(b *Buffer) error {
	if in.Source.Close != nil {
		defer func() { _ = in.Source.Close() }()
	}

	every := in.ProgressEvery
	if every <= 0 {
		every = 500
	}

	state := &intakeState{
		in:         in,
		b:          b,
		every:      every,
		total:      in.Source.Size,
		lastReport: time.Now(),
	}

	load := state.loadText
	if in.Source.Cells != nil {
		load = state.loadCells
	}
	if err := load(); err != nil {
		return err
	}

	b.detectAllColumnTypes()
	state.report()
	return nil
}

// loadCells loads rows that arrive already split. It applies the same row
// rules as the text path, though not Strict: a workbook does not record the
// blanks at the end of a row, so a short one is not missing anything.
func (s *intakeState) loadCells() error {
	s.b.mu.Lock()
	s.b.pad = ""
	s.b.mu.Unlock()

	cfg := s.in.Config
	skipLeft := cfg.SkipLines
	batch := make([][]string, 0, intakeBatchSize)
	pending := int64(0) // bytes consumed as of the last row in batch

	flush := func() error {
		if err := s.b.appendRows(batch, false); err != nil {
			return err
		}
		s.rowCount += len(batch)
		s.sinceR += len(batch)
		s.loaded = pending
		batch = batch[:0]
		return nil
	}

	for cfg.MaxLines <= 0 || s.rowCount+len(batch) < cfg.MaxLines {
		row, consumed, err := s.in.Source.Cells()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		pending = consumed

		// Blank rows count here, so that the numbers are the ones Excel shows.
		if skipLeft > 0 {
			skipLeft--
			continue
		}
		// They are gaps worth keeping, except above the header, where one would
		// be taken for it.
		if len(row) == 0 && s.rowCount+len(batch) == 0 {
			continue
		}
		if len(row) > 0 && skipLine(row[0], cfg.SkipPrefix) {
			continue
		}
		if len(row) > 0 {
			if row, err = visibleFields(row, cfg.ShowCols, cfg.HideCols); err != nil {
				return err
			}
		}
		batch = append(batch, row)

		// The first report waits for a few rows, because its caller draws on
		// it and would take a lone header for an empty file.
		if s.rowCount+len(batch) >= intakeDetectLines && (len(batch) >= intakeBatchSize || s.rowCount == 0 || s.reportDue()) {
			if err := flush(); err != nil {
				return err
			}
			s.report()
		}
	}
	return flush()
}

// byteOrderMark starts some UTF-8 files, those Excel writes among them. It is
// not part of the first field.
var byteOrderMark = []byte("\ufeff")

// loadText splits lines into fields and loads them.
func (s *intakeState) loadText() error {
	in, b := s.in, s.b

	reader := bufio.NewReader(in.Source.Reader)
	if start, _ := reader.Peek(len(byteOrderMark)); bytes.Equal(start, byteOrderMark) {
		_, _ = reader.Discard(len(byteOrderMark))
	}
	quotes := &quoteWatch{Reader: reader}
	scanner := bufio.NewScanner(quotes)
	scanner.Split(bufio.ScanLines)
	scanner.Buffer(make([]byte, intakeScanBuffer), intakeScanBuffer)

	lines := newLineFeed(scanner, in.Config)
	lines.quotes = quotes

	// What ends a quoted field depends on the separator, so it is settled from
	// plain lines, before any of them is taken as a row.
	sep, err := in.separator(lines.sample(intakeDetectLines))
	if err != nil {
		if readErr := scanError(scanner); readErr != nil {
			return readErr
		}
		return err
	}
	lines.sep = []byte(string(sep))
	b.mu.Lock()
	b.sep = sep
	b.mu.Unlock()
	s.sep = sep

	// The first rows go in by themselves, before anything is streamed.
	var head []string
	for len(head) < intakeDetectLines {
		line, ok := lines.next()
		if !ok {
			break
		}
		head = append(head, line)
	}

	s.lastReport = time.Now() // waiting on a slow stream for these lines is not overdue

	if len(head) > 0 {
		first, err := lineCSVParse(head[0], sep)
		if err == nil {
			s.cols = len(first)
		}
	}
	if err := s.appendBatch(head); err != nil {
		return err
	}
	// Tell the caller the first rows are in, so a progressive renderer can
	// paint something immediately rather than waiting for a full batch.
	s.report()

	// Reserve the row index up front, estimating the count from the source
	// size and the average line length seen so far. Growing it by appending
	// reallocates and copies repeatedly, which was the single largest source
	// of allocation in a large load.
	b.reserveRows(s.estimateRows())

	// Stream the rest in batches. Each batch parses in parallel and appends in
	// input order, so row order always matches the source.
	//
	// Lines are gathered as bytes and turned into a single string per batch,
	// from which each line and then each field is a substring. That costs one
	// allocation for a batch's text rather than one per line, which was the
	// last per-row allocation in a load.
	var raw []byte
	spans := make([][2]int, 0, intakeBatchSize)

	flush := func() error {
		if len(spans) == 0 {
			return nil
		}
		blob := string(raw)
		batch := s.lines[:0]
		for _, sp := range spans {
			batch = append(batch, blob[sp[0]:sp[1]])
		}
		s.lines = batch

		raw = raw[:0]
		spans = spans[:0]
		return s.appendBatch(batch)
	}

	for !s.done() {
		line, ok := lines.nextBytes()
		if !ok {
			break
		}
		start := len(raw)
		raw = append(raw, line...)
		spans = append(spans, [2]int{start, len(raw)})

		// Flush a full batch, or a partial one once a report is due. Waiting
		// for a full batch means a slow stream shows nothing at all until its
		// producer closes, which defeats progressive rendering.
		if len(spans) >= intakeBatchSize || s.reportDue() {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}

	return scanError(scanner)
}

// scanError returns what stopped the scanner short of the end, if anything.
func scanError(scanner *bufio.Scanner) error {
	err := scanner.Err()
	if errors.Is(err, bufio.ErrTooLong) {
		return fmt.Errorf("a line is longer than %d KB, which ftv cannot read", intakeScanBuffer/1024)
	}
	return err
}

// separator resolves the column separator: an explicit setting wins, then the
// file extension, then detection over the sampled lines.
func (in Intake) separator(head []string) (rune, error) {
	if in.Config.Sep != 0 {
		return in.Config.Sep, nil
	}

	sd := sepDetecor{}
	name := strings.TrimSuffix(strings.ToLower(in.Source.Name), ".gz")
	switch {
	case strings.HasSuffix(name, ".csv"):
		return sd.sepFromHint(head, ','), nil
	case strings.HasSuffix(name, ".tsv"):
		return sd.sepFromHint(head, '\t'), nil
	}

	if sep := sd.sepDetect(head); sep != 0 {
		return sep, nil
	}
	return 0, errors.New("ftv can't identify separator, you need to set it manually with -s")
}

// lineFeed applies the skip rules once, for every source, and puts a row that
// spans lines back together. It keeps its own countdown so the configuration it
// reads is never modified.
type lineFeed struct {
	scanner  *bufio.Scanner
	skipLeft int
	prefixes [][]byte // SkipPrefix, converted once
	sep      []byte   // the separator, needed before any row is taken
	ahead    [][]byte // lines read already but not taken yet
	row      []byte   // the last row that could span lines, reused
	quotes   *quoteWatch
}

// quoteWatch notes whether a quote has been read yet. Most files hold none, and
// looking for one in every line added a sixth to the time they take to load.
type quoteWatch struct {
	io.Reader
	seen bool
}

func (q *quoteWatch) Read(p []byte) (int, error) {
	n, err := q.Reader.Read(p)
	q.seen = q.seen || bytes.IndexByte(p[:n], '"') >= 0
	return n, err
}

// newLineFeed prepares a feed over scanner.
func newLineFeed(scanner *bufio.Scanner, cfg IntakeConfig) *lineFeed {
	prefixes := make([][]byte, 0, len(cfg.SkipPrefix))
	for _, p := range cfg.SkipPrefix {
		prefixes = append(prefixes, []byte(p))
	}
	return &lineFeed{scanner: scanner, skipLeft: cfg.SkipLines, prefixes: prefixes}
}

// peek returns the line i lines on from the next, whatever the skip rules say,
// leaving all of them to be taken.
func (lf *lineFeed) peek(i int) ([]byte, bool) {
	for len(lf.ahead) <= i {
		if !lf.scanner.Scan() {
			return nil, false
		}
		lf.ahead = append(lf.ahead, bytes.Clone(lf.scanner.Bytes()))
	}
	return lf.ahead[i], true
}

// sample returns up to n of the lines that survive the skip rules, leaving them
// to be taken as rows. It comes before any row is.
func (lf *lineFeed) sample(n int) []string {
	for ; lf.skipLeft > 0; lf.skipLeft-- {
		if !lf.scanner.Scan() {
			return nil
		}
	}
	var lines []string
	for i := 0; len(lines) < n; i++ {
		line, ok := lf.peek(i)
		if !ok {
			break
		}
		if !bytesHasAnyPrefix(line, lf.prefixes) {
			lines = append(lines, string(line))
		}
	}
	return lines
}

// nextBytes returns the next row that survives the skip rules: a line, or
// several when a quoted field holds line breaks. The bytes are only valid until
// the following call, so a caller that needs to keep them must copy them out.
func (lf *lineFeed) nextBytes() ([]byte, bool) {
	for {
		var line []byte
		switch {
		case len(lf.ahead) > 0:
			line, lf.ahead = lf.ahead[0], lf.ahead[1:]
		case lf.scanner.Scan():
			line = lf.scanner.Bytes()
		default:
			return nil, false
		}

		// Preserves existing behaviour: ScanLines strips the newline, so this
		// never fires and genuinely blank lines become rows.
		if len(line) == 1 && line[0] == '\n' {
			continue
		}
		if lf.skipLeft > 0 {
			lf.skipLeft--
			continue
		}
		if bytesHasAnyPrefix(line, lf.prefixes) {
			continue
		}
		if lf.quotes.seen {
			line = lf.wholeRow(line)
		}
		return line, true
	}
}

// wholeRow returns line with the lines that belong to the same row, which are
// those up to the end of a quoted field that line leaves open. Many files hold
// stray quotes, so unless the field is properly closed further on, line is a row
// by itself and the lines after it are left alone.
func (lf *lineFeed) wholeRow(line []byte) []byte {
	if open, _ := endsInQuotes(line, lf.sep, false); !open {
		return line
	}

	// Reading on reuses the memory that line is in.
	row := append(lf.row[:0], line...)
	for i := 0; len(row) < intakeScanBuffer; i++ {
		next, ok := lf.peek(i)
		if !ok {
			break
		}
		open, valid := endsInQuotes(next, lf.sep, true)
		if !valid {
			break
		}
		row = append(append(row, '\n'), next...)
		if !open {
			lf.ahead = lf.ahead[i+1:]
			lf.row = row
			return row
		}
	}
	lf.row = row
	return row[:len(line):len(line)]
}

// endsInQuotes reports whether a line leaves a quoted field open at its end.
// within says that it starts inside one. It is not valid if a quoted field is
// followed by something other than a separator, as a stray quote's is.
func endsInQuotes(line, sep []byte, within bool) (open, valid bool) {
	for {
		if !within {
			i := bytes.IndexByte(line, '"')
			if i < 0 {
				return false, true
			}
			if i > 0 && !bytes.HasSuffix(line[:i], sep) {
				// Within a field it is text, and so is any other up to its end.
				end := bytes.Index(line[i:], sep)
				if end < 0 {
					return false, true
				}
				line = line[i+end+len(sep):]
				continue
			}
			line = line[i+1:]
		}

		i := bytes.IndexByte(line, '"')
		if i < 0 {
			return true, true
		}
		line = line[i+1:]
		switch {
		case len(line) == 0:
			return false, true
		case line[0] == '"': // a doubled quote stands for one in the text
			line, within = line[1:], true
		case bytes.HasPrefix(line, sep):
			line, within = line[len(sep):], false
		default:
			return false, false
		}
	}
}

// next returns the next surviving row as its own string.
func (lf *lineFeed) next() (string, bool) {
	line, ok := lf.nextBytes()
	if !ok {
		return "", false
	}
	return string(line), true
}

// bytesHasAnyPrefix reports whether line starts with any of the prefixes.
func bytesHasAnyPrefix(line []byte, prefixes [][]byte) bool {
	for _, p := range prefixes {
		if bytes.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

// intakeState carries the running totals for one load.
type intakeState struct {
	in         Intake
	b          *Buffer
	sep        rune
	cols       int // fields in the first row
	every      int
	rowCount   int
	loaded     int64
	total      int64
	sinceR     int
	lastReport time.Time

	// Scratch reused across batches. Allocating these per batch accounted for
	// a fifth of a large load's allocations.
	parsed [][]string
	errs   []error
	rows   [][]string
	lines  []string
}

// estimateRows guesses the source's total row count from its size and the
// average length of the rows read so far. It returns 0 when the size is not
// knowable, as for a stream, leaving the index to grow as it goes.
func (s *intakeState) estimateRows() int {
	if s.total <= 0 || s.rowCount == 0 || s.loaded == 0 {
		return 0
	}

	avg := float64(s.loaded) / float64(s.rowCount)
	est := int(float64(s.total)/avg) + intakeBatchSize

	// A short sample can mis-estimate badly, so bound the reservation.
	if est > intakeMaxReserveRows {
		est = intakeMaxReserveRows
	}
	if m := s.in.Config.MaxLines; m > 0 && est > m {
		est = m
	}
	return est
}

// done reports whether the row limit has been reached.
func (s *intakeState) done() bool {
	return s.in.Config.MaxLines > 0 && s.rowCount >= s.in.Config.MaxLines
}

// report invokes the progress callback, if there is one.
func (s *intakeState) report() {
	s.sinceR = 0
	s.lastReport = time.Now()
	if s.in.OnProgress != nil {
		s.in.OnProgress(s.rowCount, s.loaded, s.total)
	}
}

// reportDue reports whether enough rows or enough time have passed to warrant
// another progress report.
func (s *intakeState) reportDue() bool {
	return s.sinceR >= s.every || time.Since(s.lastReport) >= intakeReportInterval
}

// appendBatch parses lines in parallel then appends them in input order.
func (s *intakeState) appendBatch(lines []string) error {
	if len(lines) == 0 {
		return nil
	}

	if cap(s.parsed) < len(lines) {
		s.parsed = make([][]string, len(lines))
		s.errs = make([]error, len(lines))
		s.rows = make([][]string, 0, len(lines))
		s.lines = make([]string, 0, len(lines))
	}
	parsed, errs := s.parsed[:len(lines)], s.errs[:len(lines)]

	// Field storage is carved per worker from one block, so parsing a batch
	// costs a few allocations rather than one per row.
	fieldsPerRow := 8
	s.b.mu.RLock()
	if s.b.colLen > 0 {
		fieldsPerRow = s.b.colLen + 1
	}
	s.b.mu.RUnlock()

	workers := runtime.NumCPU()
	if workers > intakeMaxWorkers {
		workers = intakeMaxWorkers
	}
	if workers > len(lines) {
		workers = len(lines)
	}

	var wg sync.WaitGroup
	chunk := (len(lines) + workers - 1) / workers
	for w := 0; w < workers; w++ {
		lo := w * chunk
		hi := lo + chunk
		if hi > len(lines) {
			hi = len(lines)
		}
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func(lo, hi int) {
			defer wg.Done()
			block := make([]string, 0, (hi-lo)*fieldsPerRow)
			for i := lo; i < hi; i++ {
				errs[i] = nil
				if hasQuotes(lines[i]) {
					parsed[i], errs[i] = lineCSVParse(lines[i], s.sep)
					if len(parsed[i]) < s.cols && errs[i] == nil {
						parsed[i] = withoutStrayQuotes(lines[i], s.sep, parsed[i], s.cols)
					}
					continue
				}
				if s.sep >= utf8.RuneSelf {
					parsed[i] = strings.Split(lines[i], string(s.sep))
					continue
				}
				parsed[i], block = splitFieldsInto(lines[i], s.sep, block)
			}
		}(lo, hi)
	}
	wg.Wait()

	// Collect the batch's visible rows, then append them under one lock.
	rows := s.rows[:0]
	var bytesRead int64
	for i, line := range lines {
		if s.in.Config.MaxLines > 0 && s.rowCount+len(rows) >= s.in.Config.MaxLines {
			break
		}
		if errs[i] != nil {
			return errs[i]
		}

		fields, err := visibleFields(parsed[i], s.in.Config.ShowCols, s.in.Config.HideCols)
		if err != nil {
			return err
		}
		rows = append(rows, fields)
		bytesRead += int64(len(line) + 1) // +1 for the stripped newline
	}

	if err := s.b.appendRows(rows, s.in.Config.Strict); err != nil {
		return err
	}

	s.rowCount += len(rows)
	s.sinceR += len(rows)
	s.loaded += bytesRead
	if s.reportDue() {
		s.report()
	}
	return nil
}

// visibleFields reduces a parsed row to the columns the configuration keeps.
func visibleFields(fields []string, showCols, hideCols []int) ([]string, error) {
	if len(showCols) == 0 && len(hideCols) == 0 {
		return fields, nil
	}

	visCol, err := getVisCol(showCols, hideCols, len(fields))
	if err != nil {
		return nil, err
	}

	out := make([]string, 0, len(visCol))
	for _, i := range visCol {
		if i < len(fields) {
			out = append(out, fields[i])
		}
	}
	return out, nil
}

// LoadProgress tracks how far a load has got. The loader writes it and the UI
// reads it from another goroutine, so access is guarded.
type LoadProgress struct {
	mu          sync.RWMutex
	Rows        int
	TotalBytes  int64
	LoadedBytes int64
	IsComplete  bool
}

// Set records the latest counts.
func (lp *LoadProgress) Set(rows int, loaded, total int64) {
	lp.mu.Lock()
	defer lp.mu.Unlock()
	lp.Rows, lp.LoadedBytes, lp.TotalBytes = rows, loaded, total
}

// Finish marks the load complete.
func (lp *LoadProgress) Finish() {
	lp.mu.Lock()
	defer lp.mu.Unlock()
	lp.IsComplete = true
}

// Snapshot returns a consistent view of the counts.
func (lp *LoadProgress) Snapshot() (rows int, loaded, total int64, complete bool) {
	lp.mu.RLock()
	defer lp.mu.RUnlock()
	return lp.Rows, lp.LoadedBytes, lp.TotalBytes, lp.IsComplete
}

// GetPercentage returns the loading percentage (0-100), or 0 when the total is
// unknown, as it is for a pipe.
func (lp *LoadProgress) GetPercentage() float64 {
	lp.mu.RLock()
	defer lp.mu.RUnlock()

	if lp.TotalBytes <= 0 {
		return 0
	}
	percent := float64(lp.LoadedBytes) * 100.0 / float64(lp.TotalBytes)
	if percent > 100 {
		percent = 100
	}
	return percent
}
