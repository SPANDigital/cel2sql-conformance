package main

import (
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestDDLLeavesOutLongColumns checks that an engine's DDL leaves out a column
// whose name is longer than the engine allows, and keeps every other.
func TestDDLLeavesOutLongColumns(t *testing.T) {
	c63 := strings.Repeat("a", 63)
	c64 := strings.Repeat("b", 64)
	c65 := strings.Repeat("c", 65)
	src := "t:\n  columns:\n    id: int\n    " + c63 + ": int\n    " + c64 + ": int\n    " + c65 + ": int\n" +
		"  rows:\n    - { id: 1, " + c63 + ": 1, " + c64 + ": 2, " + c65 + ": 3 }\n"
	var ds map[string]dataset
	if err := yaml.Unmarshal([]byte(src), &ds); err != nil {
		t.Fatal(err)
	}
	ddl, err := generateDDL(ds)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"postgresql": {c63},
		"mysql":      {c63, c64},
		"sqlite":     {c63, c64, c65},
		"duckdb":     {c63, c64, c65},
	}
	for engine, kept := range want {
		for _, col := range []string{c63, c64, c65} {
			has := strings.Contains(ddl[engine], col+" ")
			if has != slices.Contains(kept, col) {
				t.Errorf("%s: column of %d characters present = %v, want %v", engine, len(col), has, !has)
			}
		}
	}
}

// TestJSONLiteralKeepsDecimalPoint checks that a whole-valued double in a JSON
// value keeps its decimal point, so 1.0 is a double on every engine, while an
// int stays an int.
func TestJSONLiteralKeepsDecimalPoint(t *testing.T) {
	var v any
	if err := yaml.Unmarshal([]byte("{a: [1.0, 1, 0.5, 1e19, 1e21, true, x]}"), &v); err != nil {
		t.Fatal(err)
	}
	got, err := jsonLiteral("postgresql", v)
	if err != nil {
		t.Fatal(err)
	}
	want := `'{"a":[1.0,1,0.5,10000000000000000000.0,1e+21,true,"x"]}'`
	if got != want {
		t.Errorf("jsonLiteral = %s, want %s", got, want)
	}
}
