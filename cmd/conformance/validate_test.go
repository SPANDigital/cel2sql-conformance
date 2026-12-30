package main

import (
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The suite in this repository must pass its own validation.
func TestSuiteValidates(t *testing.T) {
	for _, p := range validate("../..") {
		t.Error(p)
	}
}

func parseCase(t *testing.T, src string) testCase {
	t.Helper()
	var tc testCase
	if err := yaml.Unmarshal([]byte(src), &tc); err != nil {
		t.Fatal(err)
	}
	return tc
}

func TestCheckCase(t *testing.T) {
	withDataset := environment{Dataset: "people"}
	without := environment{}
	ids := map[string]map[int]bool{"people": {1: true, 2: true}}

	tests := []struct {
		name string
		env  environment
		src  string
		want string // a fragment of the first problem expected; empty for none
	}{
		{"rows on every engine listed", withDataset, `
id: g/a
env: default
sql: {postgresql: x, bigquery: x}
rows: {dataset: people, ids: [1]}`, ""},
		{"text that could be run and is not", withDataset, `
id: g/a
env: default
sql: {postgresql: x}`, "needs rows, or unexecuted"},
		{"parameterized text that could be run and is not", withDataset, `
id: g/a
env: default
params: {sql: {sqlite: "x = ?"}}`, "needs rows, or unexecuted"},
		{"opt-out with a reason", withDataset, `
id: g/a
env: default
sql: {postgresql: x}
unexecuted: not a condition`, ""},
		{"rows and opt-out together", withDataset, `
id: g/a
env: default
sql: {postgresql: x}
rows: {dataset: people, ids: [1]}
unexecuted: not a condition`, "both rows and unexecuted"},
		{"only dialects that are not engines", withDataset, `
id: g/a
env: default
sql: {bigquery: x, spark: x}`, ""},
		{"opt-out where nothing could run", withDataset, `
id: g/a
env: default
sql: {bigquery: x}
unexecuted: not a condition`, "unexecuted is not needed"},
		{"errors only", withDataset, `
id: g/a
env: default
error: {dialects: [postgresql, duckdb]}`, ""},
		{"no dataset, no rows", without, `
id: g/a
env: default
sql: {postgresql: x}`, ""},
		{"opt-out without a dataset", without, `
id: g/a
env: default
sql: {postgresql: x}
unexecuted: not a condition`, "env \"default\" has none"},
		{"rows id that is not in the dataset", withDataset, `
id: g/a
env: default
sql: {postgresql: x}
rows: {dataset: people, ids: [3]}`, "rows.ids has 3"},
		{"rows with every engine excepted", withDataset, `
id: g/a
env: default
sql: {sqlite: x}
rows: {dataset: people, ids: [1], except: {sqlite: why}}`, "at least one engine"},
		{"rows.except for an engine with no sql", withDataset, `
id: g/a
env: default
sql: {postgresql: x}
rows: {dataset: people, ids: [1], except: {mysql: why}}`, "rows.except names mysql"},
		{"compile-error without type-check", withDataset, `
id: g/a
env: default
error: {kind: compile-error, dialects: [postgresql]}`, "requires: [type-check]"},
		{"compile-error with type-check", withDataset, `
id: g/a
env: default
requires: [type-check]
error: {kind: compile-error, dialects: [postgresql]}`, ""},
		{"a dialect under sql and error", withDataset, `
id: g/a
env: default
sql: {postgresql: x}
error: {dialects: [postgresql]}
rows: {dataset: people, ids: [1]}`, "postgresql appears under both"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checkCase(parseCase(t, tt.src), tt.env, ids)
			switch {
			case tt.want == "" && len(got) > 0:
				t.Errorf("want no problem, got %q", got)
			case tt.want != "" && (len(got) != 1 || !strings.Contains(got[0], tt.want)):
				t.Errorf("want one problem containing %q, got %q", tt.want, got)
			}
		})
	}
}

func TestObjectTable(t *testing.T) {
	for typ, want := range map[string]string{"object<product>": "product", " object< product > ": "product"} {
		if got, ok := objectTable(typ); !ok || got != want {
			t.Errorf("objectTable(%q) = %q, %v; want %q", typ, got, ok, want)
		}
	}
	for _, typ := range []string{"string", "list<string>", "object<product"} {
		if got, ok := objectTable(typ); ok {
			t.Errorf("objectTable(%q) = %q, want not an object type", typ, got)
		}
	}
}

// A fraction of a second is kept, and written only when there is one.
func TestSQLValueTimestampFraction(t *testing.T) {
	tests := []struct{ engine, value, want string }{
		{"postgresql", "2024-03-08T15:25:07.123Z", "'2024-03-08 15:25:07.123+00'"},
		{"duckdb", "2024-03-08T15:25:07.123456Z", "'2024-03-08 15:25:07.123456+00'"},
		{"mysql", "2024-03-08T15:25:07.123Z", "'2024-03-08 15:25:07.123'"},
		{"sqlite", "2024-03-08T15:25:07.5Z", "'2024-03-08 15:25:07.5'"},
		{"sqlite", "2024-03-08T15:25:07Z", "'2024-03-08 15:25:07'"},
		{"mysql", "2024-03-09T00:25:07.123+09:00", "'2024-03-08 15:25:07.123'"},
	}
	for _, tt := range tests {
		got, err := sqlValue(tt.engine, "timestamp", tt.value)
		if err != nil || got != tt.want {
			t.Errorf("sqlValue(%s, timestamp, %s) = %s, %v; want %s", tt.engine, tt.value, got, err, tt.want)
		}
	}
}

func TestSQLValueDatesAndJSON(t *testing.T) {
	tests := []struct {
		engine, typ string
		value       any
		want        string
	}{
		{"postgresql", "date", "1994-05-17", "'1994-05-17'"},
		{"sqlite", "time", "08:30:00", "'08:30:00'"},
		{"mysql", "datetime", "2024-01-15T09:30:00", "'2024-01-15 09:30:00'"},
		{"duckdb", "datetime", nil, "NULL"},
		{"postgresql", "jsonb", map[string]any{"brand": nil}, `'{"brand":null}'`},
		{"mysql", "json", []any{"it's", `a\b`}, `'["it''s","a\\\\b"]'`},
		{"sqlite", "json", []any{}, "'[]'"},
	}
	for _, tt := range tests {
		got, err := sqlValue(tt.engine, tt.typ, tt.value)
		if err != nil || got != tt.want {
			t.Errorf("sqlValue(%s, %s, %v) = %s, %v; want %s", tt.engine, tt.typ, tt.value, got, err, tt.want)
		}
	}
	for typ, bad := range map[string]any{"date": "17 May 1994", "time": "8.30", "datetime": "2024-01-15 09:30:00", "timestamp": 5} {
		if got, err := sqlValue("postgresql", typ, bad); err == nil {
			t.Errorf("sqlValue(postgresql, %s, %v) = %s, want an error", typ, bad, got)
		}
	}
}

// A bytes value is written in hexadecimal and becomes each engine's binary
// literal. Empty is a value, not NULL.
func TestSQLValueBytes(t *testing.T) {
	tests := []struct {
		engine string
		value  any
		want   string
	}{
		{"postgresql", "7a6fc3ab", `'\x7a6fc3ab'::bytea`},
		{"mysql", "7a6fc3ab", "X'7a6fc3ab'"},
		{"sqlite", "00ff", "X'00ff'"},
		{"duckdb", "7a6fc3ab", `'\x7A\x6F\xC3\xAB'::BLOB`},
		{"postgresql", "", `'\x'::bytea`},
		{"mysql", "", "X''"},
		{"sqlite", "", "X''"},
		{"duckdb", "", "''::BLOB"},
		{"duckdb", nil, "NULL"},
	}
	for _, tt := range tests {
		got, err := sqlValue(tt.engine, "bytes", tt.value)
		if err != nil || got != tt.want {
			t.Errorf("sqlValue(%s, bytes, %v) = %s, %v; want %s", tt.engine, tt.value, got, err, tt.want)
		}
	}
	for _, bad := range []any{"7a6", "zz", "7A6F", 1234, []any{1}} {
		if got, err := sqlValue("postgresql", "bytes", bad); err == nil {
			t.Errorf("sqlValue(postgresql, bytes, %v) = %s, want an error", bad, got)
		}
	}
}

// MySQL compares strings without regard to case by default; the fixtures must
// not.
func TestMySQLStringsAreCaseSensitive(t *testing.T) {
	if got := sqlTypes["mysql"]["string"]; !strings.Contains(got, "_as_cs") {
		t.Errorf("mysql string type is %q, want a case-sensitive collation", got)
	}
}

func TestSelfcheckSkipsUnexecutedAndExcepted(t *testing.T) {
	for _, engine := range engines {
		script, err := selfcheck("../..", engine, false)
		if err != nil {
			t.Fatal(err)
		}
		expected, err := selfcheck("../..", engine, true)
		if err != nil {
			t.Fatal(err)
		}
		if n, m := strings.Count(script, "\nSELECT ")+1, strings.Count(expected, "\n"); n != m {
			t.Errorf("%s: the script has %d statements and %d expected lines", engine, n, m)
		}
		if strings.Contains(expected, "arrays/size_list=") {
			t.Errorf("%s: arrays/size_list is unexecuted and must not be run", engine)
		}
		if engine == "sqlite" && strings.Contains(expected, "strings/starts_with=") {
			t.Errorf("sqlite: strings/starts_with is excepted and must not be run")
		}
	}
}

func TestValidateColumnAliases(t *testing.T) {
	vars := map[string]string{"nick": "string", "alt": "string", "name": "string", "row": "object<product>"}
	tests := []struct {
		name    string
		aliases map[string]string
		want    string // a fragment of the one problem expected; empty for none
	}{
		{"none", nil, ""},
		{"a plain alias", map[string]string{"nick": "usr_name"}, ""},
		{"not a variable", map[string]string{"ghost": "x"}, "not a variable"},
		{"a row", map[string]string{"row": "x"}, "row-typed"},
		{"not a plain name", map[string]string{"nick": "usr name"}, "not a plain SQL name"},
		{"its own name", map[string]string{"nick": "nick"}, "its own name"},
		{"another variable's name", map[string]string{"nick": "Name"}, "the column of \"name\" too"},
		{"two aliases on one column", map[string]string{"nick": "c", "alt": "C"}, "the column of"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var problems []string
			report := func(format string, args ...any) {
				problems = append(problems, fmt.Sprintf(format, args...))
			}
			validateColumnAliases("e", environment{Variables: vars, ColumnAliases: tt.aliases}, report)
			switch {
			case tt.want == "" && len(problems) > 0:
				t.Errorf("want no problem, got %q", problems)
			case tt.want != "" && (len(problems) == 0 || !strings.Contains(problems[0], tt.want)):
				t.Errorf("want one problem containing %q, got %q", tt.want, problems)
			}
		})
	}
}
