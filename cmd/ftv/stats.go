package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/montanaflynn/stats"
)

const (
	// maxListedValues and maxPlottedValues bound the frequencies shown, and
	// maxListedLength the length of a value among them.
	maxListedValues  = 50
	maxPlottedValues = 15
	maxListedLength  = 40
)

// columnSummary is what there is to say about a column.
type columnSummary struct {
	table [][]string // rows of a label and a figure
	plot  string
}

// summarise describes the values of a column. Numbers get figures and a
// histogram, everything else the frequency of each value.
func summarise(values []string, t ColumnType) columnSummary {
	if t == colTypeFloat {
		return summariseNumbers(values)
	}
	return summariseFrequencies(values)
}

// summariseNumbers reads the values as sorting does, so the two agree on what
// is a number. The rest are counted and left out.
func summariseNumbers(values []string) columnSummary {
	numbers := make(stats.Float64Data, 0, len(values))
	for _, value := range values {
		if n, ok := parseNumeric(value); ok {
			numbers = append(numbers, n)
		}
	}

	table := [][]string{
		{"Total values", I2S(len(values))},
		{"Valid numbers", I2S(len(numbers))},
		{"Missing/Invalid", I2S(len(values) - len(numbers))},
	}
	if len(numbers) == 0 {
		return columnSummary{append(table, []string{"No numeric data", ""}), "No data to plot"}
	}

	// These fail only for want of numbers.
	low, _ := numbers.Min()
	high, _ := numbers.Max()
	sum, _ := numbers.Sum()
	mean, _ := numbers.Mean()
	median, _ := numbers.Median()
	deviation, _ := numbers.StandardDeviation()
	variance, _ := numbers.Variance()

	// Adding numbers up leaves a remainder too small for any of them to hold,
	// which would show where the answer is zero.
	noise := max(math.Abs(low), math.Abs(high)) * float64(len(numbers)) * 0x1p-52
	if math.Abs(mean) < noise {
		sum, mean = 0, 0
	}
	if deviation < noise {
		deviation, variance = 0, 0
	}
	quartiles := stats.Quartiles{Q1: low, Q2: low, Q3: low}
	if len(numbers) > 1 { // one number has no halves to take the median of
		quartiles, _ = numbers.Quartiles()
	}

	table = append(table, [][]string{
		{"", ""},
		{"Min", formatStat(low)},
		{"Max", formatStat(high)},
		{"Range", formatStat(high - low)},
		{"Sum", formatStat(sum)},
		{"", ""},
		{"Mean", formatStat(mean)},
		{"Median", formatStat(median)},
		{"Mode", describeMode(calculateMode(numbers))},
		{"", ""},
		{"Std Dev", formatStat(deviation)},
		{"Variance", formatStat(variance)},
		{"", ""},
		{"Q1 (25%)", formatStat(quartiles.Q1)},
		{"Q2 (50%)", formatStat(quartiles.Q2)},
		{"Q3 (75%)", formatStat(quartiles.Q3)},
		{"IQR", formatStat(quartiles.Q3 - quartiles.Q1)},
	}...)
	return columnSummary{table, histogram(numbers, low, high)}
}

// calculateMode returns the most frequent value and how often it occurs. Ties
// go to the smallest value: picking whichever the map happened to yield first
// meant the reported mode changed between runs on the same data.
func calculateMode(data []float64) (float64, int) {
	if len(data) == 0 {
		return 0, 0
	}

	freq := make(map[float64]int)
	for _, v := range data {
		freq[v]++
	}

	var mode float64
	maxCount := 0
	for k, v := range freq {
		if v > maxCount || (v == maxCount && k < mode) {
			mode, maxCount = k, v
		}
	}
	return mode, maxCount
}

// histogram counts the numbers in equal steps from low to high.
func histogram(numbers []float64, low, high float64) string {
	bins := make([]int, maxPlottedValues)
	if len(numbers) < 100 {
		bins = bins[:10]
	}
	if len(numbers) < 20 {
		bins = bins[:5]
	}

	step := (high - low) / float64(len(bins))
	switch {
	case high == low:
		return "All values are identical"
	case math.IsInf(step, 0) || math.IsNaN(step):
		return "The range is too wide to plot"
	}
	for _, n := range numbers {
		bins[min(int((n-low)/step), len(bins)-1)]++
	}

	rows := make([]barRow, 0, len(bins))
	for i, label := range binLabels(low, step, len(bins)) {
		rows = append(rows, newBarRow(label, bins[i], len(numbers)))
	}
	return barChart(rows, chartBarWidth)
}

// binLabels names each bin by where it starts, with the digits it takes to tell
// it from the next. Cutting a number short would make it another number, so one
// that is too long is written with an exponent.
func binLabels(low, step float64, bins int) []string {
	stepSize := int(math.Floor(math.Log10(step)))
	decimals := 0
	if low != math.Trunc(low) || step != math.Trunc(step) {
		decimals = max(1-stepSize, 0)
	}
	in := func(format byte, decimals int) (labels []string, width int) {
		for i := range bins {
			start := low + float64(i)*step
			if math.Abs(start) < step/1000 {
				start = 0 // what rounding leaves of it may be negative
			}
			label := strconv.FormatFloat(start, format, decimals, 64)
			labels, width = append(labels, label), max(width, len(label))
		}
		return labels, width
	}
	labels, width := in('f', decimals)
	if width > maxNumberLabel {
		largest := max(math.Abs(low), math.Abs(low+float64(bins)*step))
		labels, _ = in('e', int(math.Floor(math.Log10(largest)))-stepSize+1)
	}
	return labels
}

// kv pairs a value with how often it occurs.
type kv struct {
	Key   string
	Value int
}

// ranked returns the distinct values ordered by descending frequency, ties
// broken by value so repeated runs agree.
func ranked(values []string) []kv {
	counts := make(map[string]int)
	for _, value := range values {
		counts[value]++
	}
	out := make([]kv, 0, len(counts))
	for k, v := range counts {
		out = append(out, kv{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Value != out[j].Value {
			return out[i].Value > out[j].Value
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// summariseFrequencies counts each value. The missing ones are added up too,
// and each spelling of them still has its own line.
func summariseFrequencies(values []string) columnSummary {
	found := ranked(values)
	missing := 0
	for _, each := range found {
		if isMissing(each.Key) {
			missing += each.Value
		}
	}

	table := [][]string{
		{"Total values", I2S(len(values))},
		{"Unique values", I2S(len(found))},
		{"Empty/Missing", I2S(missing)},
		{"", ""},
		{"Value", "Frequency"},
		{"─────", "─────────"},
	}
	bars := []barRow{}
	for i, each := range found {
		if i == maxListedValues {
			table = append(table, []string{"...", "(" + I2S(len(found)-i) + " more)"})
			break
		}
		name := oneLine(each.Key)
		if name == "" {
			name = "(empty)"
		}
		percent := float64(each.Value) / float64(len(values)) * 100
		table = append(table, []string{truncateText(name, maxListedLength), I2S(each.Value) + " (" + formatStat(percent) + "%)"})
		if i < maxPlottedValues {
			bars = append(bars, newBarRow(truncateText(name, chartLabelWidth), each.Value, len(values)))
		}
	}
	return columnSummary{table, barChart(bars, chartBarWidth)}
}

// describeMode reports the most common value, or says plainly that there is no
// repeated value rather than presenting an arbitrary one as "the mode".
func describeMode(mode float64, count int) string {
	if count <= 1 {
		return "none (all distinct)"
	}
	return formatStat(mode) + " (×" + I2S(count) + ")"
}

const (
	// The chart has to fit the stats panel's right-hand pane, which a standard
	// terminal leaves 38 cells, so its parts are bounded rather than sized by
	// their content. The bars give way to long labels and counts.
	chartWidth      = 38
	chartLabelWidth = 11
	chartBarWidth   = 16

	// maxNumberLabel is how long a number may be before it gets an exponent.
	maxNumberLabel = 16
)

// barRow is one labelled bar in a chart.
type barRow struct {
	label string
	value float64
	note  string
}

// newBarRow is a bar for count out of total.
func newBarRow(label string, count, total int) barRow {
	return barRow{label, float64(count), fmt.Sprintf("%d (%.0f%%)", count, float64(count)/float64(total)*100)}
}

// barChart draws labelled horizontal bars, scaled to the largest value, which
// gets barWidth cells if the chart has that many to spare.
//
// Both plots used to go through asciigraph, which draws a *line* through the
// values: a frequency distribution came out as a near-flat line that said
// nothing. Bars are what a histogram and a value count actually are.
func barChart(rows []barRow, barWidth int) string {
	if len(rows) == 0 {
		return "No data to plot"
	}

	labelWidth, noteWidth, maxValue := 0, 0, 0.0
	for _, r := range rows {
		if n := cellWidth(r.label); n > labelWidth {
			labelWidth = n
		}
		if n := cellWidth(r.note); n > noteWidth {
			noteWidth = n
		}
		if r.value > maxValue {
			maxValue = r.value
		}
	}
	barWidth = max(min(barWidth, chartWidth-labelWidth-noteWidth-2), 1)
	if maxValue <= 0 {
		maxValue = 1
	}

	var out strings.Builder
	for _, r := range rows {
		filled := int(r.value / maxValue * float64(barWidth))
		if filled == 0 && r.value > 0 {
			filled = 1
		}

		fmt.Fprintf(&out, "%s%s %s%s %*s\n",
			r.label, strings.Repeat(" ", labelWidth-cellWidth(r.label)),
			strings.Repeat("█", filled),
			strings.Repeat(" ", barWidth-filled),
			noteWidth, r.note)
	}
	return out.String()
}

// formatStat renders a statistic to four decimals, or to four digits when it is
// too small for those to show. It leaves out trailing zeros, so a column of
// whole numbers does not report its minimum as "25.0000".
func formatStat(f float64) string {
	size := math.Abs(f)
	switch {
	case f == 0: // or negative zero
		return "0"
	case size < 1e-6 || size >= 1e21:
		return strconv.FormatFloat(f, 'g', 4, 64)
	case f == math.Trunc(f):
		return strconv.FormatFloat(f, 'f', 0, 64)
	}
	s := strconv.FormatFloat(f, 'f', max(4, 3-int(math.Floor(math.Log10(size)))), 64)
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}
