package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// selfcheck checks the suite against itself: for every case with `rows`, the
// SQL text the suite expects on an engine must select the ids the suite
// expects. It prints a SQL script to run after fixtures/ddl/<engine>.sql, or,
// with expected set, the lines that script must print.
//
// Each line is "<case id>=<ids in ascending order, comma separated>".
func selfcheck(root, engine string, expected bool) (string, error) {
	if !slices.Contains(engines, engine) {
		return "", fmt.Errorf("unknown engine %q; want one of %s", engine, strings.Join(engines, ", "))
	}
	files, err := caseFiles(root)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		var cases []testCase
		if err := yaml.Unmarshal(data, &cases); err != nil {
			return "", fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		for _, tc := range cases {
			if tc.Rows == nil {
				continue
			}
			where, ok := tc.SQL[engine]
			if _, skip := tc.Rows.Except[engine]; !ok || skip {
				continue
			}
			if expected {
				ids := slices.Clone(tc.Rows.IDs)
				slices.Sort(ids)
				parts := make([]string, len(ids))
				for i, id := range ids {
					parts[i] = fmt.Sprint(id)
				}
				fmt.Fprintf(&b, "%s=%s\n", tc.ID, strings.Join(parts, ","))
				continue
			}
			label := "'" + tc.ID + "='"
			table := tc.Rows.Dataset
			switch engine {
			case "postgresql":
				fmt.Fprintf(&b, "SELECT %s || COALESCE(string_agg(id::text, ',' ORDER BY id), '') FROM %s WHERE %s;\n", label, table, where)
			case "duckdb":
				fmt.Fprintf(&b, "SELECT %s || COALESCE(string_agg(CAST(id AS VARCHAR), ',' ORDER BY id), '') FROM %s WHERE %s;\n", label, table, where)
			case "mysql":
				fmt.Fprintf(&b, "SELECT CONCAT(%s, COALESCE(GROUP_CONCAT(id ORDER BY id SEPARATOR ','), '')) FROM %s WHERE %s;\n", label, table, where)
			case "sqlite":
				fmt.Fprintf(&b, "SELECT %s || COALESCE((SELECT group_concat(id, ',') FROM (SELECT id FROM %s WHERE %s ORDER BY id)), '');\n", label, table, where)
			}
		}
	}
	return b.String(), nil
}
