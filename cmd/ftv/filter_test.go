package main

import (
	"testing"
)

func TestViewState_ApplyFilter(t *testing.T) {
	tests := []struct {
		name         string
		data         [][]string
		colIndex     int
		options      FilterOptions
		expectedRows int // including header
	}{
		{
			name: "Filter with operator 'contains'",
			data: [][]string{
				{"Name", "Status", "Age"},
				{"Alice", "Active", "30"},
				{"Bob", "Inactive", "25"},
				{"Charlie", "Active", "35"},
			},
			colIndex:     1, // Status column
			options:      FilterOptions{Query: "act", Operator: "contains", CaseSensitive: false},
			expectedRows: 4, // header + 3 rows containing "act"
		},
		{
			name: "Filter with operator 'contains' case sensitive",
			data: [][]string{
				{"Name", "Status", "Age"},
				{"Alice", "Active", "30"},
				{"Bob", "Inactive", "25"},
				{"Charlie", "active", "35"},
			},
			colIndex:     1, // Status column
			options:      FilterOptions{Query: "Active", Operator: "contains", CaseSensitive: true},
			expectedRows: 2, // header + "Active"
		},
		{
			name: "Filter with operator 'equals'",
			data: [][]string{
				{"Name", "Status", "Age"},
				{"Alice", "Active", "30"},
				{"Bob", "Inactive", "25"},
				{"Charlie", "Active", "35"},
			},
			colIndex:     1, // Status column
			options:      FilterOptions{Query: "Active", Operator: "equals", CaseSensitive: false},
			expectedRows: 3, // header + 2 "Active" rows
		},
		{
			name: "Filter with operator 'starts with'",
			data: [][]string{
				{"Name", "Status", "Age"},
				{"Alice", "Active", "30"},
				{"Bob", "Inactive", "25"},
				{"Charlie", "Activation", "35"},
			},
			colIndex:     1, // Status column
			options:      FilterOptions{Query: "Activ", Operator: "starts with", CaseSensitive: false},
			expectedRows: 3, // header + "Active", "Activation"
		},
		{
			name: "Filter with operator 'ends with'",
			data: [][]string{
				{"Name", "Status", "Age"},
				{"Alice", "Active", "30"},
				{"Bob", "Inactive", "25"},
				{"Charlie", "Proactive", "35"},
			},
			colIndex:     1, // Status column
			options:      FilterOptions{Query: "active", Operator: "ends with", CaseSensitive: false},
			expectedRows: 4, // header + "Active", "Inactive", "Proactive"
		},
		{
			name: "Filter with operator 'regex'",
			data: [][]string{
				{"Name", "Status", "Age"},
				{"Alice", "Active", "30"},
				{"Bob", "Inactive", "25"},
				{"Charlie", "Pending", "35"},
			},
			colIndex:     1, // Status column
			options:      FilterOptions{Query: "^(Act|Inact)ive$", Operator: "regex", CaseSensitive: true},
			expectedRows: 3, // header + "Active", "Inactive"
		},
		{
			name: "Filter with numeric operator '>'",
			data: [][]string{
				{"Name", "Age"},
				{"Alice", "30"},
				{"Bob", "25"},
				{"Charlie", "35"},
			},
			colIndex:     1, // Age column
			options:      FilterOptions{Query: "28", Operator: ">"},
			expectedRows: 3, // header + "30", "35"
		},
		{
			name: "Filter with numeric operator '<='",
			data: [][]string{
				{"Name", "Age"},
				{"Alice", "30"},
				{"Bob", "25"},
				{"Charlie", "28"},
			},
			colIndex:     1, // Age column
			options:      FilterOptions{Query: "28", Operator: "<="},
			expectedRows: 3, // header + "25", "28"
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := viewOf(t, tt.data...)
			rows, kept, err := v.ApplyFilter(tt.colIndex, tt.options)
			if !kept || err != nil {
				t.Fatalf("the filter was not kept: %v", err)
			}
			if total, _ := v.Dims(); total != tt.expectedRows || rows != tt.expectedRows-1 {
				t.Errorf("%d rows on screen and %d reported, want %d and the header", total, rows, tt.expectedRows-1)
			}
			for col, name := range tt.data[0] {
				if header, _ := v.Cell(0, col); header != name || v.ColumnName(col) != name {
					t.Errorf("header of column %d = %q, want %q", col, header, name)
				}
			}
			if rowFreeze, colFreeze := v.Freeze(); rowFreeze != 1 || colFreeze != 1 {
				t.Errorf("frozen rows and columns = %d, %d", rowFreeze, colFreeze)
			}
		})
	}
}

func TestViewState_ApplyFilter_EdgeCases(t *testing.T) {
	t.Run("empty table", func(t *testing.T) {
		v := NewViewState(createNewBuffer())
		if rows, kept, err := v.ApplyFilter(0, FilterOptions{Query: "test"}); rows != 0 || kept || err != nil {
			t.Errorf("rows %d, kept %v, %v", rows, kept, err)
		}
	})

	t.Run("no header", func(t *testing.T) {
		b, _ := createNewBufferWithData([][]string{{"Alice", "Active"}, {"Bob", "Inactive"}}, false)
		b.setFreeze(0, 0)
		v := NewViewState(b)
		if rows, kept, _ := v.ApplyFilter(1, FilterOptions{Query: "Active", Operator: opEquals}); rows != 1 || !kept {
			t.Errorf("rows %d, kept %v, want the one row", rows, kept)
		}
	})
}
