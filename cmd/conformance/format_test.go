package main

import (
	"testing"

	"gopkg.in/yaml.v3"
)

// Formatting must never change a value, whatever quotes, backslashes or
// white space it holds, and formatting twice must change nothing.
func TestFormatCasesKeepsValues(t *testing.T) {
	values := []string{
		`name = 'x\\'' OR 1=1 -- '`,
		`x\' OR 1=1 -- `,
		" leading",
		"trailing ",
		"a\nb",
		"tab\there",
		"",
		"plain",
		"name = ?",
		"@p1",
		"true",
		"123",
		"null",
		`say "hi"`,
		"it's",
		"a: b",
		"# not a comment",
		`C:\path`,
	}
	type item struct {
		ID  string `yaml:"id"`
		CEL string `yaml:"cel"`
	}
	in := make([]item, len(values))
	for i, v := range values {
		in[i] = item{ID: "g/n", CEL: v}
	}
	data, err := yaml.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	once, err := formatCases(data)
	if err != nil {
		t.Fatal(err)
	}
	var out []item
	if err := yaml.Unmarshal(once, &out); err != nil {
		t.Fatalf("formatted output does not parse: %v\n%s", err, once)
	}
	for i, v := range values {
		if out[i].CEL != v {
			t.Errorf("value %d changed: got %q, want %q", i, out[i].CEL, v)
		}
	}
	twice, err := formatCases(once)
	if err != nil {
		t.Fatal(err)
	}
	if string(twice) != string(once) {
		t.Errorf("formatting is not stable:\n--- once\n%s\n--- twice\n%s", once, twice)
	}
}

func TestQuoteDoublesBackslashOnlyOnMySQL(t *testing.T) {
	const v = `x\' OR 1=1 -- `
	want := map[string]string{
		"postgresql": `'x\'' OR 1=1 -- '`,
		"sqlite":     `'x\'' OR 1=1 -- '`,
		"duckdb":     `'x\'' OR 1=1 -- '`,
		"mysql":      `'x\\'' OR 1=1 -- '`,
	}
	for engine, w := range want {
		if got := quote(engine, v); got != w {
			t.Errorf("%s: got %s, want %s", engine, got, w)
		}
	}
}
