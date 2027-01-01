package main

import (
	"reflect"
	"testing"
)

func TestMultiColumnFilter(t *testing.T) {
	type filter struct {
		col  int
		spec FilterOptions
	}
	newYork := filter{2, FilterOptions{Query: "New York", Operator: opEquals}}

	for _, tt := range []struct {
		name    string
		filters []filter
		want    []string
	}{
		{"one", []filter{newYork}, []string{"Alice", "Charlie", "Eve"}},
		{"two", []filter{newYork, {3, FilterOptions{Query: "Engineering", Operator: opEquals}}}, []string{"Alice", "Charlie"}},
		{"three", []filter{newYork, {3, FilterOptions{Query: "Eng"}}, {1, FilterOptions{Query: "32", Operator: opGT}}}, []string{"Charlie"}},
		{"in another order", []filter{{1, FilterOptions{Query: "32", Operator: opGT}}, {3, FilterOptions{Query: "Eng"}}, newYork}, []string{"Charlie"}},
		{"on the same column, which replaces it", []filter{newYork, {2, FilterOptions{Query: "Chicago"}}}, []string{"David"}},
		{"with no row in common, which drops the second", []filter{newYork, {3, FilterOptions{Query: "Marketing"}}}, []string{"Alice", "Charlie", "Eve"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := viewOf(t,
				[]string{"Name", "Age", "City", "Department"},
				[]string{"Alice", "30", "New York", "Engineering"},
				[]string{"Bob", "25", "San Francisco", "Sales"},
				[]string{"Charlie", "35", "New York", "Engineering"},
				[]string{"David", "28", "Chicago", "Marketing"},
				[]string{"Eve", "32", "New York", "Sales"},
				[]string{"Frank", "45", "San Francisco", "Engineering"},
			)
			for _, f := range tt.filters {
				if _, _, err := v.ApplyFilter(f.col, f.spec); err != nil {
					t.Fatal(err)
				}
			}
			if got := v.ColumnValues(0); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("rows = %v, want %v", got, tt.want)
			}
			if got := v.ColType(1); got != colTypeFloat {
				t.Errorf("Age became %s", type2name(got))
			}
		})
	}
}
