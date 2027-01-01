package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// Excel's own sheet limits. A reference past them is damage, and trusting
	// it would let one cell commit any amount of memory.
	maxSheetRows = 1 << 20
	maxSheetCols = 1 << 14

	// sheetReadBuffer is the read size for a sheet's XML.
	sheetReadBuffer = 64 * 1024
)

var errSheetEndsEarly = errors.New("the sheet's data ends early; the file is damaged")

var (
	zipMagic = []byte("PK\x03\x04")
	oleMagic = []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")
)

// isWorkbook reports whether fn should be opened as a workbook. A file that is
// one ftv cannot read is an error. The contents decide for .xls, because
// tab-separated text is often given that name and opens perfectly well.
func isWorkbook(fn string) (bool, error) {
	ext := strings.ToLower(filepath.Ext(fn))
	switch ext {
	case ".xlsx", ".xlsm", ".xls", ".xlsb":
	default:
		return false, nil
	}

	file, err := os.Open(fn)
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	head := make([]byte, len(oleMagic))
	n, err := io.ReadFull(file, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false, err
	}
	isZip, isOLE := bytes.HasPrefix(head[:n], zipMagic), bytes.HasPrefix(head[:n], oleMagic)

	modern := ext == ".xlsx" || ext == ".xlsm"
	switch {
	case modern && isZip:
		return true, nil
	case modern && isOLE:
		return false, fmt.Errorf("%s is password-protected, or an old .xls file renamed; save it from Excel as an .xlsx without a password", fn)
	case modern:
		return false, fmt.Errorf("%s is not an Excel workbook", fn)
	case isZip || isOLE:
		return false, fmt.Errorf("%s files are not supported; save it from Excel as .xlsx", ext)
	}
	return false, nil
}

// workbook is an open .xlsx file. Sheets are read on demand, so it stays open
// for as long as the viewer runs, and several sheets may be read at once.
type workbook struct {
	sheets []sheetInfo

	name     string
	date1904 bool
	parts    map[string]*zip.File // keyed by lower-case name

	// Read once, by whichever load needs them first.
	sharedText func() ([]string, error)
	styles     func() ([]cellStyle, error)

	closer io.Closer
}

// sheetInfo is one worksheet as the workbook lists it.
type sheetInfo struct {
	name   string
	hidden bool
	part   string
}

// The parts of the package that describe it. Tags name no namespace, so the
// strict and transitional dialects both match.
type (
	xmlRelationships struct {
		Items []struct {
			ID     string `xml:"Id,attr"`
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	xmlWorkbook struct {
		Properties struct {
			Date1904 string `xml:"date1904,attr"`
		} `xml:"workbookPr"`
		Sheets []struct {
			Name  string `xml:"name,attr"`
			State string `xml:"state,attr"`
			RelID string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	xmlStyles struct {
		Formats []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		Cells []struct {
			FormatID int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
)

// openWorkbook opens a workbook and lists its worksheets.
func openWorkbook(fn string) (*workbook, error) {
	z, err := zip.OpenReader(fn)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", fn, err)
	}
	w := &workbook{name: fn, parts: make(map[string]*zip.File, len(z.File)), closer: z}
	for _, f := range z.File {
		w.parts[partKey(f.Name)] = f
	}
	if err := w.readStructure(); err != nil {
		_ = z.Close()
		return nil, fmt.Errorf("%s: %w", fn, err)
	}
	return w, nil
}

// Close releases the file.
func (w *workbook) Close() error { return w.closer.Close() }

func partKey(name string) string {
	return strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "/"))
}

// readStructure follows the package's relationships to its worksheets.
func (w *workbook) readStructure() error {
	main := "xl/workbook.xml"
	var root xmlRelationships
	if _, ok := w.parts["_rels/.rels"]; ok {
		if err := w.decodePart("_rels/.rels", &root); err != nil {
			return err
		}
	}
	for _, rel := range root.Items {
		if strings.HasSuffix(rel.Type, "/officeDocument") {
			main = strings.TrimPrefix(rel.Target, "/")
		}
	}

	var book xmlWorkbook
	if err := w.decodePart(main, &book); err != nil {
		return err
	}
	var rels xmlRelationships
	dir, base := path.Split(main)
	if err := w.decodePart(dir+"_rels/"+base+".rels", &rels); err != nil {
		return err
	}

	worksheets := map[string]string{}
	var sharedPart, stylesPart string
	for _, rel := range rels.Items {
		target := rel.Target
		if !strings.HasPrefix(target, "/") {
			target = path.Join(dir, target)
		}
		switch rel.Type[strings.LastIndex(rel.Type, "/")+1:] {
		case "worksheet":
			worksheets[rel.ID] = target
		case "sharedStrings":
			sharedPart = target
		case "styles":
			stylesPart = target
		}
	}

	w.date1904 = book.Properties.Date1904 == "1" || book.Properties.Date1904 == "true"
	w.sharedText = sync.OnceValues(func() ([]string, error) { return w.readSharedText(sharedPart) })
	w.styles = sync.OnceValues(func() ([]cellStyle, error) { return w.readStyles(stylesPart) })

	for _, s := range book.Sheets {
		// A chart sheet is listed too, but relates to no worksheet.
		if part, ok := worksheets[s.RelID]; ok {
			w.sheets = append(w.sheets, sheetInfo{
				name:   strings.Map(controlToSpace, s.Name),
				hidden: s.State == "hidden" || s.State == "veryHidden",
				part:   part,
			})
		}
	}
	if len(w.sheets) == 0 {
		return errors.New("the workbook has no worksheets")
	}
	return nil
}

// controlToSpace keeps a sheet name on one line.
func controlToSpace(r rune) rune {
	if unicode.IsControl(r) {
		return ' '
	}
	return r
}

// openPart opens one file inside the package, returning its unpacked size.
func (w *workbook) openPart(name string) (io.ReadCloser, int64, error) {
	f, ok := w.parts[partKey(name)]
	if !ok {
		return nil, 0, fmt.Errorf("%s is missing from the workbook", name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", name, err)
	}
	return r, int64(f.UncompressedSize64), nil
}

// decodePart reads a small part whole.
func (w *workbook) decodePart(name string, into any) error {
	r, _, err := w.openPart(name)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if err := xml.NewDecoder(r).Decode(into); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// readStyles returns what each cell style index means. A workbook without the
// part has no formats.
func (w *workbook) readStyles(part string) ([]cellStyle, error) {
	if part == "" {
		return nil, nil
	}
	if _, ok := w.parts[partKey(part)]; !ok {
		return nil, nil
	}
	var doc xmlStyles
	if err := w.decodePart(part, &doc); err != nil {
		return nil, err
	}
	codes := make(map[int]string, len(doc.Formats))
	for _, f := range doc.Formats {
		codes[f.ID] = f.Code
	}
	styles := make([]cellStyle, len(doc.Cells))
	for i, c := range doc.Cells {
		styles[i] = parseCellStyle(c.FormatID, codes[c.FormatID])
	}
	return styles, nil
}

// readSharedText returns the workbook's text table, which cells index into.
func (w *workbook) readSharedText(part string) ([]string, error) {
	if part == "" {
		return nil, nil
	}
	if _, ok := w.parts[partKey(part)]; !ok {
		return nil, nil
	}
	r, _, err := w.openPart(part)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()

	var texts []string
	var text textCollector
	closed := false
	dec := xml.NewDecoder(bufio.NewReaderSize(r, sheetReadBuffer))
	for {
		token, err := dec.RawToken()
		if errors.Is(err, io.EOF) {
			if !closed {
				return nil, fmt.Errorf("%s ends early", part)
			}
			return texts, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", part, err)
		}
		if end, ok := token.(xml.EndElement); ok {
			switch end.Name.Local {
			case "si":
				texts = append(texts, text.take())
			case "sst":
				closed = true
			}
		}
		text.see(token)
	}
}

// textCollector joins the <t> runs of one string, leaving out the phonetic
// readings that East Asian text carries beside it.
type textCollector struct {
	buf      []byte
	inText   bool
	phonetic bool
}

func (c *textCollector) see(token xml.Token) {
	switch t := token.(type) {
	case xml.StartElement:
		switch t.Name.Local {
		case "t":
			c.inText = true
		case "rPh":
			c.phonetic = true
		}
	case xml.EndElement:
		switch t.Name.Local {
		case "t":
			c.inText = false
		case "rPh":
			c.phonetic = false
		}
	case xml.CharData:
		if c.inText && !c.phonetic {
			c.buf = append(c.buf, t...)
		}
	}
}

func (c *textCollector) take() string {
	s := unescapeText(string(c.buf))
	c.buf = c.buf[:0]
	return s
}

var escapedChar = regexp.MustCompile(`_x[0-9A-Fa-f]{4}_`)

// unescapeText decodes the _xHHHH_ form Excel uses for characters XML cannot
// carry, most often a carriage return, and leaves one kind of line break.
func unescapeText(s string) string {
	if strings.Contains(s, "_x") {
		s = escapedChar.ReplaceAllStringFunc(s, func(m string) string {
			code, err := strconv.ParseUint(m[2:6], 16, 16)
			if err != nil {
				return m
			}
			return string(rune(code))
		})
	}
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// source returns one sheet as something Intake can load.
func (w *workbook) source(index int) (Source, error) {
	info := w.sheets[index]
	r, size, err := w.openPart(info.part)
	if err != nil {
		return Source{}, fmt.Errorf("sheet %s: %w", info.name, err)
	}

	counter := &countingReader{r: r}
	reader := &sheetReader{
		book: w,
		in:   counter,
		dec:  xml.NewDecoder(bufio.NewReaderSize(counter, sheetReadBuffer)),
	}
	return Source{
		Name:  w.name,
		Size:  size,
		Close: r.Close,
		Cells: func() ([]string, int64, error) {
			row, err := reader.next()
			if err != nil && !errors.Is(err, io.EOF) {
				err = fmt.Errorf("sheet %s: %w", info.name, err)
			}
			return row, counter.n, err
		},
	}, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// sheetReader walks a sheet's XML and yields its rows in order. Excel leaves
// blank rows out of the file, or stores them holding nothing but formatting,
// so a blank row is only yielded once a later row proves it is a gap rather
// than the end.
type sheetReader struct {
	book *workbook
	in   io.Reader
	dec  *xml.Decoder

	shared []string
	styles []cellStyle
	ready  bool

	inData  bool
	yielded int      // rows handed out so far
	row     int      // number of the row being read
	held    []string // a row with content, waiting for the gap before it
	heldRow int
	width   int // cells in the last row, to size the next
}

// next returns the following row, or io.EOF after the last one with content.
func (r *sheetReader) next() ([]string, error) {
	if !r.ready {
		var err error
		if r.shared, err = r.book.sharedText(); err != nil {
			return nil, err
		}
		if r.styles, err = r.book.styles(); err != nil {
			return nil, err
		}
		r.ready = true
	}

	if r.held == nil {
		if err := r.findRow(); err != nil {
			return nil, err
		}
	}
	r.yielded++
	if r.yielded < r.heldRow {
		return []string{}, nil
	}
	row := r.held
	r.held = nil
	return row, nil
}

// findRow reads on to the next row that has content and holds it.
func (r *sheetReader) findRow() error {
	for {
		token, err := r.dec.RawToken()
		if errors.Is(err, io.EOF) {
			// Tags are not matched up here, so a file cut between two rows
			// reads cleanly to its end. Only the closing tag proves it whole.
			return errSheetEndsEarly
		}
		if err != nil {
			return err
		}

		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "sheetData":
				r.inData = true
			case "row":
				if !r.inData {
					continue
				}
				if err := r.startRow(t); err != nil {
					return err
				}
				cells, err := r.readCells()
				if err != nil {
					return err
				}
				if len(cells) > 0 {
					r.held, r.heldRow = cells, r.row
					return nil
				}
			}
		case xml.EndElement:
			if t.Name.Local == "sheetData" {
				// Reading to the end lets zip verify the part's checksum.
				if _, err := io.Copy(io.Discard, r.in); err != nil {
					return err
				}
				return io.EOF
			}
		}
	}
}

// startRow works out which row this is. The number is optional and defaults to
// the one after the previous row.
func (r *sheetReader) startRow(t xml.StartElement) error {
	number := r.row + 1
	for _, a := range t.Attr {
		if a.Name.Local == "r" {
			n, err := strconv.Atoi(a.Value)
			if err != nil || n < number {
				return fmt.Errorf("row number %s is out of order", a.Value)
			}
			number = n
		}
	}
	if number > maxSheetRows {
		return fmt.Errorf("row %d is past Excel's limit of %d", number, maxSheetRows)
	}
	r.row = number
	return nil
}

// readCells reads up to the end of the current row and returns its cells with
// trailing blanks dropped.
func (r *sheetReader) readCells() ([]string, error) {
	cells := make([]string, 0, r.width)
	col := -1 // zero-based column of the current cell
	inCell := false
	var kind string
	var style cellStyle
	var value []byte
	inValue := false
	var inline textCollector

	for {
		token, err := r.dec.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = errSheetEndsEarly
			}
			return nil, err
		}
		inline.see(token)

		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "c":
				inCell = true
				kind, style, value = "", cellStyle{}, value[:0]
				inline = textCollector{buf: inline.buf[:0]}
				col++
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "r":
						if col, err = columnIndex(a.Value); err != nil {
							return nil, err
						}
					case "t":
						kind = a.Value
					case "s":
						if i, err := strconv.Atoi(a.Value); err == nil && i >= 0 && i < len(r.styles) {
							style = r.styles[i]
						}
					}
				}
				if col >= maxSheetCols {
					return nil, fmt.Errorf("column %d is past Excel's limit of %d", col+1, maxSheetCols)
				}
			case "v":
				inValue = true
			}

		case xml.CharData:
			if inValue {
				value = append(value, t...)
			}

		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inValue = false
			case "c":
				if !inCell {
					return nil, fmt.Errorf("row %d closes a cell it never opened; the file is damaged", r.row)
				}
				inCell = false
				text, err := r.cellText(kind, style, value, &inline)
				if err != nil {
					return nil, fmt.Errorf("cell %s: %w", cellName(col, r.row), err)
				}
				if text == "" {
					continue
				}
				for len(cells) <= col {
					cells = append(cells, "")
				}
				cells[col] = text
			case "row":
				r.width = len(cells)
				return cells, nil
			}
		}
	}
}

// cellText turns a stored value into what ftv shows, by the cell's kind.
func (r *sheetReader) cellText(kind string, style cellStyle, value []byte, inline *textCollector) (string, error) {
	switch kind {
	case "s":
		if len(value) == 0 {
			return "", nil
		}
		i, err := strconv.Atoi(string(bytes.TrimSpace(value)))
		if err != nil || i < 0 || i >= len(r.shared) {
			return "", fmt.Errorf("refers to text %s, which the workbook does not hold", value)
		}
		return r.shared[i], nil
	case "inlineStr":
		return inline.take(), nil
	case "str":
		return unescapeText(string(value)), nil
	case "e":
		return string(value), nil
	case "b":
		switch string(value) {
		case "1", "true":
			return "TRUE", nil
		case "0", "false":
			return "FALSE", nil
		}
		return string(value), nil
	case "d":
		return isoDateText(string(value)), nil
	}
	return style.render(string(value), r.book.date1904), nil
}

// isoDateText lays out a date stored as text the way serial dates are shown.
func isoDateText(s string) string {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02 15:04:05")
		}
	}
	return s
}

// columnIndex returns the zero-based column of a reference such as "BC12".
func columnIndex(ref string) (int, error) {
	col := 0
	i := 0
	for ; i < len(ref) && i < 4; i++ {
		c := ref[i] &^ 0x20 // upper case
		if c < 'A' || c > 'Z' {
			break
		}
		col = col*26 + int(c-'A') + 1
	}
	if col == 0 {
		return 0, fmt.Errorf("cell reference %s names no column", ref)
	}
	if col > maxSheetCols {
		return 0, fmt.Errorf("cell %s is past Excel's limit of %d columns", ref, maxSheetCols)
	}
	return col - 1, nil
}

// cellName is the reference for a zero-based column and one-based row.
func cellName(col, row int) string {
	name := ""
	for col++; col > 0; col = (col - 1) / 26 {
		name = string(rune('A'+(col-1)%26)) + name
	}
	return name + strconv.Itoa(row)
}
