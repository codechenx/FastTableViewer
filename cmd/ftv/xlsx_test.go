package main

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	testRels = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/>` +
		`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`</Relationships>`
	testBook = `<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
		`<sheets><sheet name="Data" sheetId="1" r:id="rId1"/></sheets></workbook>`
	testStyles = `<styleSheet><numFmts count="1"><numFmt numFmtId="164" formatCode="yyyy\-mm\-dd"/></numFmts>` +
		`<cellXfs><xf numFmtId="0"/><xf numFmtId="164"/></cellXfs></styleSheet>`
)

// writeWorkbook zips the given parts over a minimal one-sheet workbook. A part
// set to "" is left out.
func writeWorkbook(t *testing.T, parts map[string]string) string {
	t.Helper()
	all := map[string]string{
		"xl/workbook.xml":            testBook,
		"xl/_rels/workbook.xml.rels": testRels,
		"xl/sharedStrings.xml":       `<sst/>`,
		"xl/styles.xml":              testStyles,
	}
	for name, content := range parts {
		all[name] = content
	}

	fn := filepath.Join(t.TempDir(), "book.xlsx")
	file, err := os.Create(fn)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	for name, content := range all {
		if content == "" {
			continue
		}
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(z.Close(), file.Close()); err != nil {
		t.Fatal(err)
	}
	return fn
}

func sheetXML(rows string) string {
	return `<worksheet><sheetData>` + rows + `</sheetData></worksheet>`
}

// readSheet returns every row of one sheet as the reader supplies it.
func readSheet(t *testing.T, fn string, index int) ([][]string, error) {
	t.Helper()
	book, err := openWorkbook(fn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = book.Close() }()
	src, err := book.source(index)
	if err != nil {
		return nil, err
	}
	defer func() { _ = src.Close() }()

	var rows [][]string
	for {
		row, consumed, err := src.Cells()
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return rows, err
		}
		if consumed <= 0 || consumed > src.Size {
			t.Fatalf("consumed %d of %d bytes", consumed, src.Size)
		}
		rows = append(rows, row)
	}
}

func TestCellStyle_Render(t *testing.T) {
	tests := []struct {
		name     string
		id       int
		code     string
		raw      string
		date1904 bool
		want     string
	}{
		{"general rounds to 15 digits", 0, "", "0.30000000000000004", false, "0.3"},
		{"general keeps long integers readable", 0, "", "1234567890123450", false, "1234567890123450"},
		{"general expands a small exponent", 0, "", "1.0000000000000001E-3", false, "0.001"},
		{"not a number passes through", 0, "", "abc", false, "abc"},
		{"empty stays empty", 164, "m/d/yy", "", false, ""},
		{"currency", 164, "$#,##0.00", "1204.5", false, "1204.5"},
		{"accounting", 164, `_($* #,##0.00_);_($* (#,##0.00);_($* "-"??_);_(@_)`, "-33.25", false, "-33.25"},
		{"percent", 164, "0.0%", "0.125", false, "0.125"},
		{"padded", 164, "00000", "501", false, "00501"},
		{"padded negative", 164, "00000", "-501", false, "-00501"},
		{"padded fraction keeps its value", 164, "00000", "1.5", false, "1.5"},
		{"short date", 164, "m/d/yy", "45582", false, "2024-10-17"},
		{"built-in date", 14, "", "45582", false, "2024-10-17"},
		{"built-in date and time", 22, "", "45582.645833333336", false, "2024-10-17 15:30:00"},
		{"date format keeps a hidden time", 14, "", "45582.645833333336", false, "2024-10-17 15:30:00"},
		{"midnight keeps its time", 164, "yyyy-mm-dd hh:mm", "45582", false, "2024-10-17 00:00:00"},
		{"rounds up across midnight", 22, "", "45582.99999999", false, "2024-10-18 00:00:00"},
		{"month only", 164, "mmm yyyy", "45566", false, "2024-10-01"},
		{"locale prefix", 164, "[$-409]mmmm d, yyyy;@", "45582", false, "2024-10-17"},
		{"time", 164, "h:mm AM/PM", "0.5", false, "12:00:00"},
		{"time format keeps a hidden date", 164, "h:mm", "45582.5", false, "2024-10-17 12:00:00"},
		{"duration", 164, "[h]:mm", "1.5", false, "36:00:00"},
		{"built-in duration", 46, "", "1.5", false, "36:00:00"},
		{"colour is not a date", 164, "[Red]0.00", "7", false, "7"},
		{"quoted text is not a date", 164, `"day" 0`, "7", false, "7"},
		{"escaped text is not a date", 164, `0\d`, "7", false, "7"},
		{"scientific is not a date", 164, "0.00E+00", "7", false, "7"},
		{"1904 system", 164, "m/d/yy", "1000", true, "1906-09-27"},
		{"before the phantom leap day", 14, "", "59", false, "1900-02-28"},
		{"the phantom leap day", 14, "", "60", false, "1900-02-29"},
		{"after the phantom leap day", 14, "", "61", false, "1900-03-01"},
		{"negative date is only a number", 14, "", "-1", false, "-1"},
		{"date past year 9999 is only a number", 14, "", "99999999", false, "99999999"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseCellStyle(tt.id, tt.code).render(tt.raw, tt.date1904); got != tt.want {
				t.Errorf("render(%q) with %d %q = %q, want %q", tt.raw, tt.id, tt.code, got, tt.want)
			}
		})
	}
}

func TestXlsx_CellKinds(t *testing.T) {
	fn := writeWorkbook(t, map[string]string{
		"xl/sharedStrings.xml": `<sst><si><t>plain</t></si>` +
			`<si><r><t>rich </t></r><r><rPr><b/></rPr><t>text</t></r></si>` +
			`<si><t>東京</t><rPh sb="0" eb="2"><t>トウキョウ</t></rPh></si>` +
			`<si><t>two_x000D_&#10;lines _x005F_x0041_</t></si></sst>`,
		"xl/worksheets/sheet1.xml": sheetXML(
			`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c><c r="D1" t="s"><v>3</v></c></row>` +
				`<row r="2"><c r="A2" t="inlineStr"><is><r><t>in</t></r><r><t>line</t></r></is></c><c r="B2" t="b"><v>1</v></c><c r="C2" t="b"><v>0</v></c><c r="D2" t="e"><v>#N/A</v></c></row>` +
				`<row r="3"><c r="A3" t="str"><f>"a"&amp;"b"</f><v>ab</v></c><c r="B3"><f>SUM(1,2)</f><v>3</v></c><c r="C3"><f>NOW()</f></c><c r="D3" s="1"><v>45582</v></c></row>` +
				`<row><c><v>1</v></c><c t="d"><v>2024-10-17T15:30:00Z</v></c><c t="d"><v>2024-10-17</v></c></row>`),
	})
	got, err := readSheet(t, fn, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"plain", "rich text", "東京", "two\nlines _x0041_"},
		{"inline", "TRUE", "FALSE", "#N/A"},
		{"ab", "3", "", "2024-10-17"},
		{"1", "2024-10-17 15:30:00", "2024-10-17"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %q\nwant   %q", got, want)
	}
}

func TestXlsx_GapsAndTrailingBlanks(t *testing.T) {
	fn := writeWorkbook(t, map[string]string{"xl/worksheets/sheet1.xml": sheetXML(
		`<row r="2"><c r="B2"><v>1</v></c><c r="C2" s="1"/></row>` +
			`<row r="3"><c r="A3" s="1"/></row>` +
			`<row r="5"><c r="A5"><v>2</v></c></row>` +
			`<row r="6"><c r="A6" s="1"/></row><row r="900"/>`)})
	got, err := readSheet(t, fn, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("got %d rows %q, want 5: gaps kept, trailing blanks dropped", len(got), got)
	}
	for _, blank := range []int{0, 2, 3} {
		if len(got[blank]) != 0 {
			t.Errorf("row %d = %q, want blank", blank+1, got[blank])
		}
	}
	if !reflect.DeepEqual(got[1], []string{"", "1"}) || !reflect.DeepEqual(got[4], []string{"2"}) {
		t.Errorf("content rows = %q, %q", got[1], got[4])
	}
}

func TestXlsx_SheetList(t *testing.T) {
	book, err := openWorkbook("../../data/test/workbook.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = book.Close() }()
	var got []string
	for _, s := range book.sheets {
		label := s.name
		if s.hidden {
			label += "*"
		}
		got = append(got, label)
	}
	// The fixture also holds a chart sheet, which has no cells to show.
	if want := []string{"Summary", "Q1", "Q2", "Lookup*", "Empty"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sheets = %q, want %q", got, want)
	}
}

func TestXlsx_ToleratesPackageVariations(t *testing.T) {
	row := sheetXML(`<row r="1"><c r="A1"><v>7</v></c></row>`)
	for name, parts := range map[string]map[string]string{
		"part name case": {"xl/worksheets/Sheet1.xml": row},
		"absolute target": {
			"xl/_rels/workbook.xml.rels": strings.Replace(testRels, `"worksheets/`, `"/xl/worksheets/`, 1),
			"xl/worksheets/sheet1.xml":   row,
		},
		"prefixed elements": {"xl/worksheets/sheet1.xml": `<x:worksheet xmlns:x="urn:x"><x:sheetData><x:row r="1"><x:c r="A1"><x:v>7</x:v></x:c></x:row></x:sheetData></x:worksheet>`},
		"no strings or styles": {
			"xl/worksheets/sheet1.xml": row,
			"xl/sharedStrings.xml":     "",
			"xl/styles.xml":            "",
		},
		"workbook elsewhere": {
			"_rels/.rels":                 `<Relationships><Relationship Id="r" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="other/book.xml"/></Relationships>`,
			"other/book.xml":              testBook,
			"other/_rels/book.xml.rels":   testRels,
			"other/worksheets/sheet1.xml": row,
			"xl/workbook.xml":             "",
			"xl/_rels/workbook.xml.rels":  "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := readSheet(t, writeWorkbook(t, parts), 0)
			if err != nil || !reflect.DeepEqual(got, [][]string{{"7"}}) {
				t.Errorf("rows = %q, error = %v", got, err)
			}
		})
	}
}

func TestXlsx_DamageIsAnErrorNotAShorterTable(t *testing.T) {
	first := `<row r="1"><c r="A1"><v>1</v></c></row>`
	for name, tt := range map[string]struct{ sheet, want string }{
		"cut between rows":         {`<worksheet><sheetData>` + first, "ends early"},
		"cut inside a tag":         {`<worksheet><sheetData>` + first + `<row r="2"><c r=`, "Data"},
		"no sheet data":            {`<worksheet></worksheet>`, "ends early"},
		"shared text out of range": {sheetXML(`<row r="1"><c r="A1" t="s"><v>5</v></c></row>`), "A1"},
		"shared text not a number": {sheetXML(`<row r="1"><c r="A1" t="s"><v>x</v></c></row>`), "A1"},
		"row past Excel's limit":   {sheetXML(`<row r="1048577"><c><v>1</v></c></row>`), "row"},
		"column past the limit":    {sheetXML(`<row r="1"><c r="XFE1"><v>1</v></c></row>`), "column"},
		"rows out of order":        {sheetXML(`<row r="5"><c><v>1</v></c></row><row r="2"><c><v>1</v></c></row>`), "row"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := readSheet(t, writeWorkbook(t, map[string]string{"xl/worksheets/sheet1.xml": tt.sheet}), 0)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one mentioning %q", err, tt.want)
			}
		})
	}
}

func TestIsWorkbook(t *testing.T) {
	const ole = "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1 old"
	for _, tt := range []struct {
		name, content string
		want          bool
		wantErr       string
	}{
		{"book.xlsx", "PK\x03\x04", true, ""},
		{"BOOK.XLSM", "PK\x03\x04", true, ""},
		{"table.csv", "a,b\n", false, ""},
		{"export.xls", "a\tb\n1\t2\n", false, ""}, // tab-separated text is often named .xls
		{"tiny.xls", "a", false, ""},
		{"old.xls", ole, false, ".xlsx"},
		{"binary.xlsb", "PK\x03\x04", false, ".xlsx"},
		{"locked.xlsx", ole, false, "password"},
		{"text.xlsx", "a,b\n", false, "not an Excel workbook"},
		{"empty.xlsx", "", false, "not an Excel workbook"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fn := filepath.Join(t.TempDir(), tt.name)
			if err := os.WriteFile(fn, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := isWorkbook(fn)
			if got != tt.want {
				t.Errorf("isWorkbook = %v, want %v", got, tt.want)
			}
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// cellsSource supplies rows the way a workbook sheet does.
func cellsSource(rows ...[]string) Source {
	i := 0
	return Source{Size: int64(len(rows)), Cells: func() ([]string, int64, error) {
		if i == len(rows) {
			return nil, int64(i), io.EOF
		}
		i++
		return rows[i-1], int64(i), nil
	}}
}

func TestWorkbook_LoadsThroughIntake(t *testing.T) {
	blank := []string{}
	for _, tt := range []struct {
		name string
		cfg  IntakeConfig
		in   [][]string
		want [][]string
	}{
		{
			"missing cells are blank, also when a later row is wider", IntakeConfig{},
			[][]string{{"a", "b"}, {"1"}, {"1", "2", "3"}, {"x"}},
			[][]string{{"a", "b", ""}, {"1", "", ""}, {"1", "2", "3"}, {"x", "", ""}},
		},
		{
			"leading blanks go, later gaps stay", IntakeConfig{},
			[][]string{blank, blank, {"a"}, blank, {"1"}},
			[][]string{{"a"}, {""}, {"1"}},
		},
		{
			"skipping a title also skips the blank under it", IntakeConfig{SkipLines: 2},
			[][]string{blank, {"Report title"}, blank, {"a", "b"}, {"1", "2"}},
			[][]string{{"a", "b"}, {"1", "2"}},
		},
		{
			"prefix tests the first cell", IntakeConfig{SkipPrefix: []string{"#"}},
			[][]string{{"# note", "x"}, {"a", "#b"}, {"#1"}, {"2"}},
			[][]string{{"a", "#b"}, {"2", ""}},
		},
		{
			"row limit", IntakeConfig{MaxLines: 2},
			[][]string{{"a"}, {"1"}, {"2"}},
			[][]string{{"a"}, {"1"}},
		},
		{
			"strict does not object to trailing blanks", IntakeConfig{Strict: true},
			[][]string{{"a", "b"}, {"1"}},
			[][]string{{"a", "b"}, {"1", ""}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := createNewBuffer()
			if err := (Intake{Source: cellsSource(tt.in...), Config: tt.cfg}).Into(b); err != nil {
				t.Fatal(err)
			}
			got := make([][]string, b.rowLen)
			for column := 0; column < b.colLen; column++ {
				for row, value := range tableColumn(b, column) {
					got[row] = append(got[row], value)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("rows = %q\nwant   %q", got, tt.want)
			}
		})
	}
}

func TestWorkbook_ProgressAndOrder(t *testing.T) {
	rows := [][]string{{"n"}}
	for i := 1; i <= 3*intakeBatchSize; i++ {
		rows = append(rows, []string{I2S(i)})
	}
	var reports []int
	b := createNewBuffer()
	in := Intake{Source: cellsSource(rows...), ProgressEvery: 1, OnProgress: func(n int, loaded, total int64) {
		reports = append(reports, n)
		if loaded > total {
			t.Errorf("loaded %d of %d", loaded, total)
		}
	}}
	if err := in.Into(b); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(b.cont, rows) {
		t.Fatal("rows changed order or value")
	}
	// A caller draws on the first report, and takes a lone header for an empty file.
	if reports[0] < intakeDetectLines || reports[len(reports)-1] != len(rows) {
		t.Errorf("reports ran %d..%d, want at least %d first and %d last", reports[0], reports[len(reports)-1], intakeDetectLines, len(rows))
	}
}

func TestWorkbook_ValuesFixture(t *testing.T) {
	book, err := openWorkbook("../../data/test/values.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = book.Close() }()
	src, err := book.source(0)
	if err != nil {
		t.Fatal(err)
	}
	b := createNewBuffer()
	if err := (Intake{Source: src}).Into(b); err != nil {
		t.Fatal(err)
	}
	want := []struct {
		name, value string
		kind        ColumnType
	}{
		{"date", "2024-10-17", colTypeDate},
		{"datetime", "2024-10-17 15:30:00", colTypeDate},
		{"time", "12:00:00", colTypeStr},
		{"duration", "36:00:00", colTypeStr},
		{"currency", "1204.5", colTypeFloat},
		{"negative", "-33.25", colTypeFloat},
		{"percent", "0.125", colTypeFloat},
		{"postcode", "00501", colTypeFloat},
		{"boolean", "TRUE", colTypeStr},
		{"sum", "0.3", colTypeFloat},
		{"text", "007", colTypeFloat},
	}
	for i, w := range want {
		if b.cont[0][i] != w.name || b.cont[1][i] != w.value || b.getColType(i) != w.kind {
			t.Errorf("column %d = %q %q %s, want %q %q %s", i,
				b.cont[0][i], b.cont[1][i], type2name(b.getColType(i)), w.name, w.value, type2name(w.kind))
		}
	}
}
