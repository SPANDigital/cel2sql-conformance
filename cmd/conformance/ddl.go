package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// sqlTypes maps a neutral column type to the type each engine stores it as.
//
// MySQL and SQLite have no array type, so lists are stored as JSON, which is
// also what the cel2sql MySQL and SQLite dialects expect. Maps are JSON on
// every engine. SQLite has no boolean, date or time type: booleans are 0 and
// 1, and dates and times are text in the form its date and time functions
// return.
//
// A list<list<string>> is a two-dimensional TEXT[] on PostgreSQL, whose inner
// lists must all have one length, and a VARCHAR[][] on DuckDB. A
// session_timestamp is an instant like a timestamp, stored on MySQL in the
// TIMESTAMP type, which MySQL converts to and from the session time zone. A
// map<string,uint> is JSON whose numbers may exceed 2^63.
//
// json and jsonb hold any JSON value. They differ only on PostgreSQL, which
// has both types and different operators for each.
//
// MySQL compares strings without regard to case unless the column says
// otherwise, and CEL compares them exactly. So a string column is declared
// with a collation that is case-sensitive, accent-sensitive and does not pad.
var sqlTypes = map[string]map[string]string{
	"postgresql": {
		"string": "TEXT", "int": "BIGINT", "double": "DOUBLE PRECISION", "bool": "BOOLEAN",
		"timestamp": "TIMESTAMPTZ", "bytes": "BYTEA", "list<string>": "TEXT[]", "list<int>": "BIGINT[]",
		"list<list<string>>": "TEXT[]", "session_timestamp": "TIMESTAMPTZ",
		"map<string,string>": "JSONB", "map<string,int>": "JSONB", "map<string,uint>": "JSONB", "map<string,list<string>>": "JSONB", "map<string,list<int>>": "JSONB", "map<string,list<double>>": "JSONB",
		"date": "DATE", "time": "TIME", "datetime": "TIMESTAMP", "json": "JSON", "jsonb": "JSONB",
	},
	"mysql": {
		"string": "VARCHAR(255) COLLATE utf8mb4_0900_as_cs", "int": "BIGINT", "double": "DOUBLE", "bool": "BOOLEAN",
		"timestamp": "DATETIME(6)", "bytes": "VARBINARY(255)", "list<string>": "JSON", "list<int>": "JSON",
		"list<list<string>>": "JSON", "session_timestamp": "TIMESTAMP(6) NULL",
		"map<string,string>": "JSON", "map<string,int>": "JSON", "map<string,uint>": "JSON", "map<string,list<string>>": "JSON", "map<string,list<int>>": "JSON", "map<string,list<double>>": "JSON",
		"date": "DATE", "time": "TIME", "datetime": "DATETIME", "json": "JSON", "jsonb": "JSON",
	},
	"sqlite": {
		"string": "TEXT", "int": "INTEGER", "double": "REAL", "bool": "INTEGER",
		"timestamp": "TEXT", "bytes": "BLOB", "list<string>": "TEXT", "list<int>": "TEXT",
		"list<list<string>>": "TEXT", "session_timestamp": "TEXT",
		"map<string,string>": "TEXT", "map<string,int>": "TEXT", "map<string,uint>": "TEXT", "map<string,list<string>>": "TEXT", "map<string,list<int>>": "TEXT", "map<string,list<double>>": "TEXT",
		"date": "TEXT", "time": "TEXT", "datetime": "TEXT", "json": "TEXT", "jsonb": "TEXT",
	},
	"duckdb": {
		"string": "VARCHAR", "int": "BIGINT", "double": "DOUBLE", "bool": "BOOLEAN",
		"timestamp": "TIMESTAMPTZ", "bytes": "BLOB", "list<string>": "VARCHAR[]", "list<int>": "BIGINT[]",
		"list<list<string>>": "VARCHAR[][]", "session_timestamp": "TIMESTAMPTZ",
		"map<string,string>": "JSON", "map<string,int>": "JSON", "map<string,uint>": "JSON", "map<string,list<string>>": "JSON", "map<string,list<int>>": "JSON", "map<string,list<double>>": "JSON",
		"date": "DATE", "time": "TIME", "datetime": "TIMESTAMP", "json": "JSON", "jsonb": "JSON",
	},
}

// zonelessLayouts gives, for each column type that holds a date or time with
// no zone, the form it is written in datasets.yaml and the form it takes in
// SQL.
var zonelessLayouts = map[string][2]string{
	"date":     {"2006-01-02", "2006-01-02"},
	"time":     {"15:04:05", "15:04:05"},
	"datetime": {"2006-01-02T15:04:05", "2006-01-02 15:04:05"},
}

// utcStatement sets the session time zone, so that a timestamp written
// without an offset is read as UTC. SQLite has no session time zone.
var utcStatement = map[string]string{
	"postgresql": "SET TIME ZONE 'UTC';",
	"mysql":      "SET time_zone = '+00:00';",
	"duckdb":     "SET TimeZone = 'UTC';",
}

// columnNameLimit is the longest column name, in bytes, that an engine
// accepts: PostgreSQL truncates a longer name to 63 bytes (NAMEDATALEN - 1),
// and MySQL refuses one of more than 64 characters. An engine's DDL leaves
// out a column whose name is longer, so that the fixtures can hold the
// columns that pin the limits of the other dialects (SPEC.md, "Limits",
// "Column names"). The names are ASCII, so bytes and characters agree.
// SQLite and DuckDB have no limit.
var columnNameLimit = map[string]int{
	"postgresql": 63,
	"mysql":      64,
}

// reservedColumns lists, per engine, the columns of the fixtures whose names
// are reserved words of that engine (SPEC.md, "Reserved words"). The fixture
// SQL writes names bare, as cel2sql does, so an engine's DDL leaves such a
// column out; a case that reads it fails with invalid-field-name there. key
// is reserved on MySQL, and names a column of SQLite's and DuckDB's json_each
// (SPEC.md, "Columns of a loop source").
var reservedColumns = map[string]map[string]bool{
	"mysql": {"key": true},
}

// engineColumns returns the columns of d that engine can hold, in file order,
// and the types of all of them.
func engineColumns(engine string, d dataset) ([]string, map[string]string) {
	cols, types := d.columns()
	limit, hasLimit := columnNameLimit[engine]
	kept := cols[:0:0]
	for _, col := range cols {
		if hasLimit && len(col) > limit {
			continue
		}
		if reservedColumns[engine][col] {
			continue
		}
		kept = append(kept, col)
	}
	return kept, types
}

const ddlHeader = `-- Generated by "conformance ddl" from fixtures/datasets.yaml. Do not edit.
--
-- One statement per line. A runner executes the lines in order, skipping
-- blank lines and lines that start with "--".
`

func generateDDL(datasets map[string]dataset) (map[string]string, error) {
	names := make([]string, 0, len(datasets))
	for name := range datasets {
		names = append(names, name)
	}
	sort.Strings(names)

	out := map[string]string{}
	for _, engine := range engines {
		var b strings.Builder
		b.WriteString(ddlHeader)
		if stmt := utcStatement[engine]; stmt != "" {
			b.WriteString("\n" + stmt + "\n")
		}
		for _, name := range names {
			d := datasets[name]
			cols, types := engineColumns(engine, d)
			defs := make([]string, len(cols))
			for i, col := range cols {
				defs[i] = col + " " + sqlTypes[engine][types[col]]
				if col == "id" {
					defs[i] += " PRIMARY KEY"
				}
			}
			fmt.Fprintf(&b, "\nDROP TABLE IF EXISTS %s;\n", name)
			fmt.Fprintf(&b, "CREATE TABLE %s (%s);\n", name, strings.Join(defs, ", "))
			for _, row := range d.Rows {
				vals := make([]string, len(cols))
				for i, col := range cols {
					v, err := sqlValue(engine, types[col], row[col])
					if err != nil {
						return nil, fmt.Errorf("dataset %s, row id %v, column %s: %w", name, row["id"], col, err)
					}
					vals[i] = v
				}
				fmt.Fprintf(&b, "INSERT INTO %s (%s) VALUES (%s);\n", name, strings.Join(cols, ", "), strings.Join(vals, ", "))
			}
		}
		out[engine] = b.String()
	}
	return out, nil
}

// quote writes s as a string literal for the engine. MySQL treats a backslash
// inside a quoted string as an escape character, so it is doubled there.
//
// A line break cannot appear in the file, which holds one statement per line,
// so a value with one is written as its lines joined by the engine's
// character function: 'a' || chr(10) || 'b'.
func quote(engine, s string) string {
	if strings.Contains(s, "\r") {
		panic("fixture strings must not contain carriage returns")
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if engine == "mysql" {
			line = strings.ReplaceAll(line, `\`, `\\`)
		}
		lines[i] = "'" + strings.ReplaceAll(line, "'", "''") + "'"
	}
	if len(lines) == 1 {
		return lines[0]
	}
	switch engine {
	case "mysql":
		return "CONCAT(" + strings.Join(lines, ", CHAR(10), ") + ")"
	case "sqlite":
		return strings.Join(lines, " || char(10) || ")
	default:
		return strings.Join(lines, " || chr(10) || ")
	}
}

func sqlValue(engine, typ string, v any) (string, error) {
	if v == nil {
		return "NULL", nil
	}
	switch typ {
	case "string":
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("want a string, got %T", v)
		}
		return quote(engine, s), nil
	case "int":
		n, ok := v.(int)
		if !ok {
			return "", fmt.Errorf("want an integer, got %T", v)
		}
		return fmt.Sprint(n), nil
	case "double":
		switch n := v.(type) {
		case float64:
			return fmt.Sprint(n), nil
		case int:
			return fmt.Sprintf("%d.0", n), nil
		}
		return "", fmt.Errorf("want a number, got %T", v)
	case "bool":
		b, ok := v.(bool)
		if !ok {
			return "", fmt.Errorf("want a boolean, got %T", v)
		}
		if engine == "sqlite" {
			if b {
				return "1", nil
			}
			return "0", nil
		}
		return strings.ToUpper(fmt.Sprint(b)), nil
	case "timestamp", "session_timestamp":
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("want an RFC 3339 string, got %T", v)
		}
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return "", err
		}
		// A fraction of a second is written only when there is one, to at
		// most the microsecond every engine keeps.
		text := t.UTC().Format("2006-01-02 15:04:05.999999")
		switch engine {
		case "postgresql", "duckdb":
			return "'" + text + "+00'", nil
		default:
			return "'" + text + "'", nil
		}
	case "date", "time", "datetime":
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("want a string, got %T", v)
		}
		layouts := zonelessLayouts[typ]
		t, err := time.Parse(layouts[0], s)
		if err != nil {
			return "", fmt.Errorf("want the form %s: %w", layouts[0], err)
		}
		return "'" + t.Format(layouts[1]) + "'", nil
	case "json", "jsonb":
		return jsonLiteral(engine, v)
	case "bytes":
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("want bytes as a quoted hexadecimal string, got %T", v)
		}
		b, err := hex.DecodeString(s)
		if err != nil || s != strings.ToLower(s) {
			return "", fmt.Errorf("want bytes as lower-case hexadecimal, two digits per byte, got %q", s)
		}
		return bytesLiteral(engine, b), nil
	case "list<string>", "list<int>", "list<list<string>>":
		items, ok := v.([]any)
		if !ok {
			return "", fmt.Errorf("want a list, got %T", v)
		}
		if engine == "mysql" || engine == "sqlite" {
			return jsonLiteral(engine, items)
		}
		elem := strings.TrimSuffix(strings.TrimPrefix(typ, "list<"), ">")
		parts := make([]string, len(items))
		for i, item := range items {
			p, err := sqlValue(engine, elem, item)
			if err != nil {
				return "", err
			}
			parts[i] = p
		}
		cast := sqlTypes[engine][typ]
		if engine == "postgresql" {
			// A list of lists is a two-dimensional array, whose rows must
			// all have the same length: the inner lists are written as
			// ARRAY[...] without a cast of their own.
			for i := range parts {
				parts[i] = strings.TrimSuffix(parts[i], "::TEXT[]")
			}
			return "ARRAY[" + strings.Join(parts, ", ") + "]::" + cast, nil
		}
		if strings.HasPrefix(elem, "list<") {
			for i := range parts {
				parts[i] = strings.TrimSuffix(strings.TrimPrefix(parts[i], "CAST("), " AS VARCHAR[])")
			}
		}
		return "CAST([" + strings.Join(parts, ", ") + "] AS " + cast + ")", nil
	case "map<string,string>", "map<string,int>", "map<string,uint>", "map<string,list<string>>", "map<string,list<int>>", "map<string,list<double>>":
		m, ok := v.(map[string]any)
		if !ok {
			return "", fmt.Errorf("want a map, got %T", v)
		}
		return jsonLiteral(engine, m)
	}
	return "", fmt.Errorf("unknown column type %q", typ)
}

// bytesLiteral writes b as a literal of the engine's binary type.
//
// PostgreSQL reads '\x7a6f' as bytea in hex form, given the type. MySQL and
// SQLite read X'7a6f' as a binary string. DuckDB has no hex form for a whole
// value: a string cast to BLOB keeps each ASCII character as one byte and
// reads \xHH as one byte, so every byte is written as \xHH.
func bytesLiteral(engine string, b []byte) string {
	switch engine {
	case "postgresql":
		return `'\x` + hex.EncodeToString(b) + `'::bytea`
	case "duckdb":
		var s strings.Builder
		for _, c := range b {
			fmt.Fprintf(&s, `\x%02X`, c)
		}
		return "'" + s.String() + "'::BLOB"
	default:
		return "X'" + hex.EncodeToString(b) + "'"
	}
}

func jsonLiteral(engine string, v any) (string, error) {
	data, err := json.Marshal(decimalFloats(v))
	if err != nil {
		return "", err
	}
	return quote(engine, string(data)), nil
}

// wholeFloat is a float64 that marshals with a decimal point where
// encoding/json would write a whole number as an integer: 1.0 stays 1.0, so
// a fixture's JSON double is a double on each engine and not an integer
// (MySQL's JSON_TYPE DOUBLE, SQLite's real, DuckDB's DOUBLE).
type wholeFloat float64

func (f wholeFloat) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(float64(f))
	if err != nil {
		return nil, err
	}
	if !strings.ContainsAny(string(data), ".eE") {
		data = append(data, '.', '0')
	}
	return data, nil
}

// decimalFloats returns v with every float64 inside it a wholeFloat.
func decimalFloats(v any) any {
	switch x := v.(type) {
	case float64:
		return wholeFloat(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = decimalFloats(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = decimalFloats(e)
		}
		return out
	default:
		return v
	}
}
