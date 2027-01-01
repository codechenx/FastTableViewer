package main

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestSummarise_Numbers(t *testing.T) {
	got := summarise([]string{"2", "4", "4", "4", "5", "5", "7", "9", "n/a", "many"}, colTypeFloat)
	want := [][]string{
		{"Total values", "10"},
		{"Valid numbers", "8"},
		{"Missing/Invalid", "2"},
		{"", ""},
		{"Min", "2"},
		{"Max", "9"},
		{"Range", "7"},
		{"Sum", "40"},
		{"", ""},
		{"Mean", "5"},
		{"Median", "4.5"},
		{"Mode", "4 (×3)"},
		{"", ""},
		{"Std Dev", "2"},
		{"Variance", "4"},
		{"", ""},
		{"Q1 (25%)", "4"},
		{"Q2 (50%)", "4.5"},
		{"Q3 (75%)", "6"},
		{"IQR", "2"},
	}
	if !reflect.DeepEqual(got.table, want) {
		t.Errorf("the table is\n%q, want\n%q", got.table, want)
	}
}

func TestSummarise_Frequencies(t *testing.T) {
	values := []string{"pear", "fig", "pear", "apple", "fig", "pear", "NA", ""}
	for _, colType := range []ColumnType{colTypeStr, colTypeDate} {
		got := summarise(values, colType)
		want := [][]string{
			{"Total values", "8"},
			{"Unique values", "5"},
			{"Empty/Missing", "2"},
			{"", ""},
			{"Value", "Frequency"},
			{"─────", "─────────"},
			{"pear", "3 (37.5%)"},
			{"fig", "2 (25%)"},
			{"(empty)", "1 (12.5%)"}, // ties go by value
			{"NA", "1 (12.5%)"},
			{"apple", "1 (12.5%)"},
		}
		if !reflect.DeepEqual(got.table, want) {
			t.Errorf("%s: the table is\n%q, want\n%q", type2name(colType), got.table, want)
		}
		lines := strings.Split(got.plot, "\n")
		if !strings.HasPrefix(lines[0], "pear ") || !strings.HasSuffix(lines[0], "3 (38%)") || strings.Count(lines[0], "█") != chartBarWidth {
			t.Errorf("%s: the first bar is %q", type2name(colType), lines[0])
		}
	}
}

func TestSummarise_ListsTheMostFrequentOnly(t *testing.T) {
	values := []string{"often", "often"}
	for i := range 60 {
		values = append(values, strconv.Itoa(100+i))
	}
	got := summarise(values, colTypeStr)
	listed := got.table[6:]
	if len(listed) != maxListedValues+1 || listed[0][0] != "often" || !reflect.DeepEqual(listed[maxListedValues], []string{"...", "(11 more)"}) {
		t.Errorf("61 values are listed as %d lines, from %q to %q", len(listed), listed[0], listed[len(listed)-1])
	}
	if bars := strings.Count(got.plot, "\n"); bars != maxPlottedValues {
		t.Errorf("%d bars, want %d", bars, maxPlottedValues)
	}
}

func TestSummarise_Histogram(t *testing.T) {
	values := []string{}
	for i := range 11 {
		values = append(values, strconv.Itoa(i))
	}
	counts := []string{}
	for _, line := range strings.Split(strings.TrimSpace(summarise(values, colTypeFloat).plot), "\n") {
		fields := strings.Fields(line)
		counts = append(counts, fields[0]+": "+fields[2])
	}
	if want := []string{"0: 2", "2: 2", "4: 2", "6: 2", "8: 3"}; !reflect.DeepEqual(counts, want) {
		t.Errorf("the bins are %v, want %v", counts, want) // the last one takes the highest
	}
}

func TestSummarise_HistogramStepsFollowTheCount(t *testing.T) {
	for count, want := range map[int]int{19: 5, 20: 10, 99: 10, 100: 20} {
		values := []string{}
		for i := range count {
			values = append(values, strconv.Itoa(i))
		}
		if got := strings.Count(summarise(values, colTypeFloat).plot, "\n"); got != want {
			t.Errorf("%d numbers are in %d bins, want %d", count, got, want)
		}
	}
}

func TestSummarise_NothingToPlot(t *testing.T) {
	for _, tt := range []struct {
		name    string
		values  []string
		colType ColumnType
		plot    string
	}{
		{"no rows of text", nil, colTypeStr, "No data to plot"},
		{"no rows of numbers", nil, colTypeFloat, "No data to plot"},
		{"no numbers", []string{"x", "NA"}, colTypeFloat, "No data to plot"},
		{"one number over and over", []string{"42", "42", "42"}, colTypeFloat, "All values are identical"},
		{"infinity", []string{"1", "2", "inf"}, colTypeFloat, "The range is too wide to plot"},
		{"both infinities", []string{"-inf", "2", "inf"}, colTypeFloat, "The range is too wide to plot"},
	} {
		got := summarise(tt.values, tt.colType)
		if got.plot != tt.plot {
			t.Errorf("%s: the plot is %q, want %q", tt.name, got.plot, tt.plot)
		}
		if len(got.table) == 0 || got.table[0][1] != strconv.Itoa(len(tt.values)) {
			t.Errorf("%s: the table is %q", tt.name, got.table)
		}
	}
}

func BenchmarkSummariseNumbers(b *testing.B) {
	values := make([]string, 1000)
	for i := range values {
		values[i] = F2S(float64(i) * 1.5)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		summarise(values, colTypeFloat)
	}
}

func BenchmarkSummariseFrequencies(b *testing.B) {
	values := make([]string, 1000)
	for i := range values {
		values[i] = string(rune('A' + i%5))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		summarise(values, colTypeStr)
	}
}
