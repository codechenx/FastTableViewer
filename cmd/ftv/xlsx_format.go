package main

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// cellStyle is what a cell's number format says about the value stored under
// it. Excel stores a date, a price and a postcode all as plain numbers, so the
// format is the only thing that tells them apart.
type cellStyle struct {
	date    bool // names a day, month or year
	clock   bool // names hours, minutes or seconds
	elapsed bool // counts hours past 24, as [h]:mm does
	pad     int  // digits to pad to, for a format such as 00000
}

const (
	secondsPerDay = 24 * 60 * 60

	// maxDateSerial is 9999-12-31, the last date Excel can show.
	maxDateSerial = 2958465

	// phantomLeapDay is 1900-02-29. It never happened, but Excel counts it, so
	// every serial after it is one day further on than the calendar says.
	phantomLeapDay = 60
)

var (
	formatElapsed  = regexp.MustCompile(`(?i)\[(h+|m+|s+)\]`)
	formatLiterals = regexp.MustCompile(`"[^"]*"|\\.|_.|\*.|\[[^\]]*\]`)
	formatAmPm     = regexp.MustCompile(`(?i)am/pm|a/p`)
	formatPadded   = regexp.MustCompile(`^0{2,}$`)
)

// parseCellStyle reads a number format: its code when the workbook defines
// one, otherwise its built-in id.
func parseCellStyle(id int, code string) cellStyle {
	if code == "" {
		switch {
		case id >= 14 && id <= 17, id >= 27 && id <= 31, id == 36, id >= 50 && id <= 54, id == 57, id == 58:
			return cellStyle{date: true}
		case id == 22:
			return cellStyle{date: true, clock: true}
		case id == 46:
			return cellStyle{clock: true, elapsed: true}
		case id >= 18 && id <= 21, id >= 32 && id <= 35, id == 45, id == 47, id == 55, id == 56:
			return cellStyle{clock: true}
		}
		return cellStyle{}
	}

	elapsed := formatElapsed.MatchString(code)
	code = formatLiterals.ReplaceAllString(code, "")
	code = formatAmPm.ReplaceAllString(code, "")
	code, _, _ = strings.Cut(code, ";") // the first section covers positive values
	code = strings.ToLower(strings.TrimSpace(code))

	if formatPadded.MatchString(code) {
		return cellStyle{pad: len(code)}
	}
	if code == "general" {
		return cellStyle{}
	}
	clock := elapsed || strings.ContainsAny(code, "hs")
	return cellStyle{
		// A lone m is a month; beside hours or seconds it is minutes.
		date:    strings.ContainsAny(code, "dy") || strings.Contains(code, "m") && !clock,
		clock:   clock,
		elapsed: elapsed,
	}
}

// render turns a stored number into the text ftv shows. Dates become a layout
// that dateFormats recognises; anything else shows its underlying value, so
// that it sorts and summarises as a number.
func (s cellStyle) render(raw string, date1904 bool) string {
	if !s.date && !s.clock && s.pad == 0 && isShortDecimal(raw) {
		return raw
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsInf(value, 0) || math.IsNaN(value) {
		return raw
	}

	switch {
	case s.date || s.clock:
		if value >= 0 && value < maxDateSerial+1 {
			return s.renderTime(value, date1904)
		}
	case s.pad > 0 && value == math.Trunc(value) && math.Abs(value) < 1e15:
		width := s.pad
		if value < 0 {
			width++ // %0*d counts the sign
		}
		return fmt.Sprintf("%0*d", width, int64(value))
	}
	return roundedNumber(value)
}

// renderTime writes a serial date. A part the format hides is still shown when
// it is there: a date column holding a time would otherwise look equal where
// it is not.
func (s cellStyle) renderTime(value float64, date1904 bool) string {
	total := int64(math.Round(value * secondsPerDay))
	days, seconds := total/secondsPerDay, total%secondsPerDay
	clock := func(seconds int64) string {
		return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
	}

	if !s.date && (s.elapsed || days == 0) {
		return clock(total)
	}

	var date string
	switch {
	case date1904:
		date = time.Date(1904, 1, 1+int(days), 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	case days == phantomLeapDay:
		date = "1900-02-29"
	case days < phantomLeapDay:
		date = time.Date(1899, 12, 31+int(days), 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	default:
		date = time.Date(1899, 12, 30+int(days), 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	}
	if s.clock || seconds != 0 {
		return date + " " + clock(seconds)
	}
	return date
}

// isShortDecimal reports whether raw is a plain decimal that already fits in
// Excel's 15 significant digits, which is nearly every number in a sheet.
func isShortDecimal(raw string) bool {
	if raw == "" || len(raw) > 15 {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; (c < '0' || c > '9') && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

// roundedNumber drops the digits past the 15th, as Excel does, so that 0.1+0.2
// reads 0.3.
func roundedNumber(value float64) string {
	if rounded, err := strconv.ParseFloat(strconv.FormatFloat(value, 'g', 15, 64), 64); err == nil {
		value = rounded
	}
	if abs := math.Abs(value); abs != 0 && (abs < 1e-6 || abs >= 1e21) {
		return strconv.FormatFloat(value, 'g', -1, 64)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}
