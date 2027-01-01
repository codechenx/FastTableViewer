package main

import (
	"reflect"
	"testing"
)

func TestViewState_Search(t *testing.T) {
	table := [][]string{
		{"Name", "Email", "Age"},
		{"John", "john@test.com", "25"},
		{"Jane", "jane@example.org", "30"},
		{"Bob", "bob123@test.com", "35"},
	}
	for _, tt := range []struct {
		name string
		spec MatchSpec
		want []SearchResult
	}{
		{"any case", MatchSpec{Query: "john"}, []SearchResult{{1, 0}, {1, 1}}},
		{"matching case", MatchSpec{Query: "John", CaseSensitive: true}, []SearchResult{{1, 0}}},
		{"part of a cell", MatchSpec{Query: "an"}, []SearchResult{{2, 0}, {2, 1}}},
		{"nothing", MatchSpec{Query: "xyz"}, []SearchResult{}},
		{"the header too", MatchSpec{Query: "mail"}, []SearchResult{{0, 1}}},
		{"regex", MatchSpec{Query: `@test\.com$`, Operator: opRegex}, []SearchResult{{1, 1}, {3, 1}}},
		{"regex on numbers", MatchSpec{Query: `\d+$`, Operator: opRegex}, []SearchResult{{1, 2}, {2, 2}, {3, 2}}},
		{"regex matching case", MatchSpec{Query: `^J`, Operator: opRegex, CaseSensitive: true}, []SearchResult{{1, 0}, {2, 0}}},
		{"regex in any case", MatchSpec{Query: `^j`, Operator: opRegex}, []SearchResult{{1, 0}, {2, 0}, {1, 1}, {2, 1}}},
		{"regex with alternatives", MatchSpec{Query: `John|Bob`, Operator: opRegex}, []SearchResult{{1, 0}, {3, 0}, {1, 1}, {3, 1}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := viewOf(t, table...)
			found, err := v.Search(tt.spec)
			if err != nil {
				t.Fatal(err)
			}
			if got := allMatches(v); found != len(tt.want) || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("%d matches, %v; want %v", found, got, tt.want)
			}
		})
	}
}
