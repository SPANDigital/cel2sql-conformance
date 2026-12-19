package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// rowEngines are the engines the self-check runs on: the four SQL engines,
// whose script runs after fixtures/ddl/<engine>.sql, and OpenSearch, which
// `conformance opensearch` loads and queries over HTTP.
var rowEngines = append(slices.Clone(engines), "opensearch")

// rowCheck is one case the self-check runs on an engine.
type rowCheck struct {
	tc    testCase
	where string
}

// rowChecks returns the cases with `rows` that have SQL on the engine and do
// not except it, in file order.
func rowChecks(root, engine string) ([]rowCheck, error) {
	if !slices.Contains(rowEngines, engine) {
		return nil, fmt.Errorf("unknown engine %q; want one of %s", engine, strings.Join(rowEngines, ", "))
	}
	files, err := caseFiles(root)
	if err != nil {
		return nil, err
	}
	var out []rowCheck
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var cases []testCase
		if err := yaml.Unmarshal(data, &cases); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		for _, tc := range cases {
			if tc.Rows == nil {
				continue
			}
			where, ok := tc.SQL[engine]
			if _, skip := tc.Rows.Except[engine]; !ok || skip {
				continue
			}
			out = append(out, rowCheck{tc, where})
		}
	}
	return out, nil
}

// osParamsLabel marks the line of a case's parameterized SQL.
const osParamsLabel = " (params)"

// selfcheck checks the suite against itself: for every case with `rows`, the
// SQL text the suite expects on an engine must select the ids the suite
// expects. It prints a SQL script to run after fixtures/ddl/<engine>.sql, or,
// with expected set, the lines that script must print.
//
// Each line is "<case id>=<ids in ascending order, comma separated>".
//
// OpenSearch has no SQL client to run a script with. For it the script is
// one request of the SQL plugin per line, as JSON, which `conformance
// opensearch <url>` sends after loading fixtures/opensearch; that command
// prints the lines. On OpenSearch the parameterized SQL of a case is run too,
// with its values bound, and its line is labelled "<case id> (params)".
func selfcheck(root, engine string, expected bool) (string, error) {
	checks, err := rowChecks(root, engine)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, c := range checks {
		tc, where := c.tc, c.where
		if expected {
			ids := slices.Clone(tc.Rows.IDs)
			slices.Sort(ids)
			fmt.Fprintf(&b, "%s=%s\n", tc.ID, joinIDs(ids))
			if engine == "opensearch" && hasOpenSearchParams(tc) {
				fmt.Fprintf(&b, "%s%s=%s\n", tc.ID, osParamsLabel, joinIDs(ids))
			}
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
		case "opensearch":
			qs, err := openSearchQueries(c)
			if err != nil {
				return "", err
			}
			// Encode leaves < and > as they are, so the SQL stays readable.
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(false)
			for _, q := range qs {
				if err := enc.Encode(q); err != nil {
					return "", err
				}
			}
		}
	}
	return b.String(), nil
}

func hasOpenSearchParams(tc testCase) bool {
	if tc.Params == nil {
		return false
	}
	_, ok := tc.Params.SQL["opensearch"]
	return ok
}

// openSearchQueries returns the queries for one case: its inline SQL and, if
// it has any, its parameterized SQL with the values bound.
//
// The query is SELECT id FROM <dataset> AS <dataset> WHERE <sql>. The alias
// lets the expected text qualify a column with the name of a row variable
// (product.price): the plugin's current engine resolves a qualifier only when
// it is an alias, and without one falls back to its legacy engine. The plugin
// returns at most 200 rows unless told otherwise, more than any dataset has.
func openSearchQueries(c rowCheck) ([]osCheck, error) {
	tc := c.tc
	table := tc.Rows.Dataset
	out := []osCheck{{Label: tc.ID, Query: fmt.Sprintf("SELECT id FROM %s AS %s WHERE %s", table, table, c.where)}}
	if !hasOpenSearchParams(tc) {
		return out, nil
	}
	params := []any{}
	for _, node := range tc.Params.Values {
		var v map[string]any
		if err := node.Decode(&v); err != nil {
			return nil, fmt.Errorf("%s: %w", tc.ID, err)
		}
		p, err := osParam(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", tc.ID, err)
		}
		params = append(params, p)
	}
	return append(out, osCheck{
		Label:  tc.ID + osParamsLabel,
		Query:  fmt.Sprintf("SELECT id FROM %s AS %s WHERE %s", table, table, tc.Params.SQL["opensearch"]),
		Params: params,
	}), nil
}

// openSearchChecks returns every query the self-check runs on OpenSearch.
func openSearchChecks(root string) ([]osCheck, error) {
	checks, err := rowChecks(root, "opensearch")
	if err != nil {
		return nil, err
	}
	var out []osCheck
	for _, c := range checks {
		qs, err := openSearchQueries(c)
		if err != nil {
			return nil, err
		}
		out = append(out, qs...)
	}
	return out, nil
}
