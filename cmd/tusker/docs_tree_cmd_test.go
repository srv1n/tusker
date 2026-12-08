package main

import (
	"testing"

	"tusker/internal/docgraph"
)

func TestDocsFindWeakFlagsMissesAndBodyScrapes(t *testing.T) {
	for _, test := range []struct {
		name   string
		result docgraph.FindResult
		weak   bool
	}{
		{"no hit", docgraph.FindResult{Query: "kubernetes"}, true},
		{"body only", docgraph.FindResult{Query: "kubernetes", Matches: []docgraph.Match{{Score: 1}}}, true},
		{"some terms only", docgraph.FindResult{Query: "disk quota", AnyTerm: true, Matches: []docgraph.Match{{Score: 8}}}, true},
		{"read_when per term", docgraph.FindResult{Query: "disk space", Matches: []docgraph.Match{{Score: 8}}}, true},
		{"keyword", docgraph.FindResult{Query: "oauth", Matches: []docgraph.Match{{Score: 8}}}, false},
		{"subject and body", docgraph.FindResult{Query: "flaky tests", Matches: []docgraph.Match{{Score: 10}}}, false},
	} {
		if got := docsFindWeak(test.result); got != test.weak {
			t.Errorf("%s: weak = %v, want %v", test.name, got, test.weak)
		}
	}
}
