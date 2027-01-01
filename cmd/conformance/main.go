// Command conformance maintains the cel2sql conformance suite.
//
//	conformance validate   check every data file; exit 1 on any problem
//	conformance fmt        rewrite the case files in canonical style
//	conformance ddl        regenerate fixtures/ddl/<dialect>.sql and
//	                       fixtures/opensearch/<dataset>.json and .ndjson
//	conformance parity     regenerate PARITY.md from each implementation's
//	                       gaps.yaml on GitHub
//	conformance selfcheck <engine>   print a SQL script that runs every case
//	                                 with `rows` on that engine
//	conformance expected <engine>    print what that script must output
//	conformance opensearch <url>     load fixtures/opensearch into the
//	                                 OpenSearch at url, run every case with
//	                                 `rows` there and print what it selects,
//	                                 in the form of `expected opensearch`
//	conformance site [-out dir] [-offline]
//	                       write the static website to dir (default _site in
//	                       the suite root); -offline does not fetch the
//	                       implementations' gaps.yaml
//
// validate also fails when fmt or ddl would change a file, so CI catches a
// hand edit that was not followed by either command.
package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	root, err := findRoot()
	if err != nil {
		fatal(err)
	}
	if os.Args[1] == "site" {
		if err := siteCommand(root, os.Args[2:]); err != nil {
			fatal(err)
		}
		return
	}
	if len(os.Args) > 3 {
		usage()
	}
	switch os.Args[1] {
	case "validate":
		problems := validate(root)
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, p)
		}
		if len(problems) > 0 {
			fmt.Fprintf(os.Stderr, "%d problem(s)\n", len(problems))
			os.Exit(1)
		}
		fmt.Println("ok")
	case "fmt":
		if err := formatAll(root, true); err != nil {
			fatal(err)
		}
	case "ddl":
		if err := writeDDL(root, true); err != nil {
			fatal(err)
		}
	case "parity":
		if err := writeParity(root, ""); err != nil {
			fatal(err)
		}
	case "selfcheck", "expected":
		if len(os.Args) != 3 {
			usage()
		}
		out, err := selfcheck(root, os.Args[2], os.Args[1] == "expected")
		if err != nil {
			fatal(err)
		}
		fmt.Print(out)
	case "opensearch":
		if len(os.Args) != 3 {
			usage()
		}
		if err := runOpenSearch(root, os.Args[2], os.Stdout); err != nil {
			fatal(err)
		}
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: conformance validate|fmt|ddl|parity|selfcheck <engine>|expected <engine>|opensearch <url>|site [-out dir] [-offline]")
	os.Exit(2)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}

// findRoot walks up from the working directory to the directory holding
// environments.yaml.
func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "environments.yaml")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("environments.yaml not found in this directory or any parent")
		}
		dir = parent
	}
}

func caseFiles(root string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(root, "cases", "*.yaml"))
	sort.Strings(files)
	return files, err
}

// --- data model -----------------------------------------------------------

var (
	dialects    = []string{"postgresql", "mysql", "sqlite", "duckdb", "bigquery", "spark", "opensearch"}
	engines     = []string{"postgresql", "mysql", "sqlite", "duckdb"}
	columnTypes = map[string]bool{
		"string": true, "int": true, "double": true, "bool": true, "timestamp": true, "bytes": true,
		"list<string>": true, "list<int>": true, "list<list<string>>": true,
		"map<string,string>": true, "map<string,int>": true, "map<string,uint>": true, "map<string,list<string>>": true, "map<string,list<int>>": true, "map<string,list<double>>": true,
		"session_timestamp": true, "date": true, "time": true, "datetime": true, "json": true, "jsonb": true,
	}
)

type testCase struct {
	ID          string            `yaml:"id"`
	Note        string            `yaml:"note"`
	CEL         string            `yaml:"cel"`
	Env         string            `yaml:"env"`
	Requires    []string          `yaml:"requires"`
	SQL         map[string]string `yaml:"sql"`
	Unsupported map[string]string `yaml:"unsupported"`
	Params      *struct {
		SQL    map[string]string `yaml:"sql"`
		Values []yaml.Node       `yaml:"values"`
	} `yaml:"params"`
	Error *struct {
		Kind     string   `yaml:"kind"`
		Dialects []string `yaml:"dialects"`
	} `yaml:"error"`
	Rows *struct {
		Dataset string            `yaml:"dataset"`
		IDs     []int             `yaml:"ids"`
		Except  map[string]string `yaml:"except"`
	} `yaml:"rows"`
	Unexecuted string `yaml:"unexecuted"`
}

// executable reports whether the case expects SQL text, inline or
// parameterized, on at least one engine. Only then is there anything to run.
func (tc testCase) executable() bool {
	for _, engine := range rowEngines {
		if _, ok := tc.SQL[engine]; ok {
			return true
		}
		if tc.Params != nil {
			if _, ok := tc.Params.SQL[engine]; ok {
				return true
			}
		}
	}
	return false
}

type environment struct {
	Dataset   string                   `yaml:"dataset"`
	Requires  []string                 `yaml:"requires"`
	Variables map[string]string        `yaml:"variables"`
	Functions []string                 `yaml:"functions"`
	Schemas   map[string][]schemaField `yaml:"schemas"`
	// ColumnAliases maps a variable's CEL name to the SQL name of its
	// column, which a runner passes to the port's column-aliases option.
	ColumnAliases map[string]string `yaml:"column_aliases"`
}

// column is the SQL name of the column behind variable v: its alias, or v.
func (e environment) column(v string) string {
	if c, ok := e.ColumnAliases[v]; ok {
		return c
	}
	return v
}

type schemaField struct {
	Name string `yaml:"name"`
}

type dataset struct {
	Columns yaml.Node        `yaml:"columns"`
	Rows    []map[string]any `yaml:"rows"`
}

// columns returns the column names in file order with their types.
func (d dataset) columns() (names []string, types map[string]string) {
	types = map[string]string{}
	for i := 0; i+1 < len(d.Columns.Content); i += 2 {
		name := d.Columns.Content[i].Value
		names = append(names, name)
		types[name] = d.Columns.Content[i+1].Value
	}
	return names, types
}

func loadYAML(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(data, into)
}

func loadDatasets(root string) (map[string]dataset, error) {
	var ds map[string]dataset
	err := loadYAML(filepath.Join(root, "fixtures", "datasets.yaml"), &ds)
	return ds, err
}

// --- validate ---------------------------------------------------------------

// plainName is the form of a column alias: a SQL name that needs no quoting
// on any dialect.
var plainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validateColumnAliases checks an environment's column_aliases: each names a
// declared variable that is not a row, and maps it to a plain name that is
// not the CEL name of another variable and is no other variable's column.
func validateColumnAliases(name string, env environment, report func(string, ...any)) {
	columns := map[string][]string{}
	for v := range env.Variables {
		c := strings.ToLower(env.column(v))
		columns[c] = append(columns[c], v)
	}
	keys := make([]string, 0, len(env.ColumnAliases))
	for v := range env.ColumnAliases {
		keys = append(keys, v)
	}
	sort.Strings(keys)
	for _, v := range keys {
		c := env.ColumnAliases[v]
		typ, declared := env.Variables[v]
		switch {
		case !declared:
			report("environments.yaml: %s: column_aliases names %q, which is not a variable of the environment", name, v)
		case strings.HasPrefix(typ, "object<"):
			report("environments.yaml: %s: column_aliases names %q, a row-typed variable, which has no column of its own", name, v)
		case !plainName.MatchString(c):
			report("environments.yaml: %s: the column alias %q of %q is not a plain SQL name", name, c, v)
		case c == v:
			report("environments.yaml: %s: the column alias of %q is its own name", name, v)
		case len(columns[strings.ToLower(c)]) > 1:
			others := slices.DeleteFunc(slices.Clone(columns[strings.ToLower(c)]), func(o string) bool { return o == v })
			slices.Sort(others)
			report("environments.yaml: %s: the column alias %q of %q is, ignoring case, the column of %q too", name, c, v, strings.Join(others, ", "))
		}
	}
}

func validate(root string) []string {
	var problems []string
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	var envs map[string]environment
	if err := loadYAML(filepath.Join(root, "environments.yaml"), &envs); err != nil {
		return []string{"environments.yaml: " + err.Error()}
	}
	datasets, err := loadDatasets(root)
	if err != nil {
		return []string{"fixtures/datasets.yaml: " + err.Error()}
	}

	datasetIDs := map[string]map[int]bool{}
	for name, d := range datasets {
		names, types := d.columns()
		if len(names) == 0 || names[0] != "id" || types["id"] != "int" {
			report("fixtures/datasets.yaml: %s: the first column must be `id: int`", name)
		}
		for _, col := range names {
			if !columnTypes[types[col]] {
				report("fixtures/datasets.yaml: %s.%s: unknown column type %q", name, col, types[col])
			}
		}
		datasetIDs[name] = map[int]bool{}
		for i, row := range d.Rows {
			id, ok := row["id"].(int)
			if !ok {
				report("fixtures/datasets.yaml: %s row %d: missing integer id", name, i+1)
				continue
			}
			if datasetIDs[name][id] {
				report("fixtures/datasets.yaml: %s: duplicate id %d", name, id)
			}
			datasetIDs[name][id] = true
			for col := range row {
				if col == osRowKey {
					continue
				}
				if _, ok := types[col]; !ok {
					report("fixtures/datasets.yaml: %s row id %d: unknown column %q", name, id, col)
				}
			}
			if v, ok := row[osRowKey]; ok {
				override, isMap := v.(map[string]any)
				if !isMap {
					report("fixtures/datasets.yaml: %s row id %d: %s must be a map from columns to values", name, id, osRowKey)
				}
				for col := range override {
					if t := types[col]; t != "json" && t != "jsonb" {
						report("fixtures/datasets.yaml: %s row id %d: %s replaces %q, which is not a JSON column", name, id, osRowKey, col)
					}
				}
			}
		}
	}
	for name, env := range envs {
		validateColumnAliases(name, env, report)
		if env.Dataset == "" {
			continue
		}
		d, ok := datasets[env.Dataset]
		if !ok {
			report("environments.yaml: %s: unknown dataset %q", name, env.Dataset)
			continue
		}
		_, types := d.columns()
		for v, typ := range env.Variables {
			// A variable typed as a row of a table is backed by the whole
			// dataset, which must carry that table's name and columns.
			if table, ok := objectTable(typ); ok {
				if table != env.Dataset {
					report("environments.yaml: %s: variable %q is a row of %q, but the dataset is %q", name, v, table, env.Dataset)
				}
				for _, f := range env.Schemas[table] {
					if _, ok := types[f.Name]; !ok {
						report("environments.yaml: %s: schema field %s.%s has no column in dataset %q", name, table, f.Name, env.Dataset)
					}
				}
				continue
			}
			if c := env.column(v); c != v {
				if _, ok := types[c]; !ok {
					report("environments.yaml: %s: variable %q has the column alias %q, which is not a column of dataset %q", name, v, c, env.Dataset)
				}
			} else if _, ok := types[v]; !ok {
				report("environments.yaml: %s: variable %q has no column in dataset %q", name, v, env.Dataset)
			}
		}
	}

	compiler := jsonschema.NewCompiler()
	schema, err := compiler.Compile(filepath.Join(root, "schema", "cases.schema.json"))
	if err != nil {
		return append(problems, "schema/cases.schema.json: "+err.Error())
	}

	files, err := caseFiles(root)
	if err != nil {
		return append(problems, err.Error())
	}
	seen := map[string]string{}
	for _, path := range files {
		rel, _ := filepath.Rel(root, path)
		data, err := os.ReadFile(path)
		if err != nil {
			report("%s: %v", rel, err)
			continue
		}
		var instance any
		if err := yaml.Unmarshal(data, &instance); err != nil {
			report("%s: %v", rel, err)
			continue
		}
		if err := schema.Validate(instance); err != nil {
			report("%s: %v", rel, err)
			continue
		}
		var cases []testCase
		if err := yaml.Unmarshal(data, &cases); err != nil {
			report("%s: %v", rel, err)
			continue
		}
		group := strings.TrimSuffix(filepath.Base(path), ".yaml")
		for _, tc := range cases {
			if !strings.HasPrefix(tc.ID, group+"/") {
				report("%s: %s: id must start with %q", rel, tc.ID, group+"/")
			}
			if other, dup := seen[tc.ID]; dup {
				report("%s: %s: id already used in %s", rel, tc.ID, other)
			}
			seen[tc.ID] = rel
			env, ok := envs[tc.Env]
			if !ok {
				report("%s: %s: unknown env %q", rel, tc.ID, tc.Env)
			}
			for _, p := range checkCase(tc, env, datasetIDs) {
				report("%s: %s: %s", rel, tc.ID, p)
			}
		}
		formatted, err := formatCases(data)
		if err != nil {
			report("%s: %v", rel, err)
		} else if !bytes.Equal(formatted, data) {
			report("%s: not in canonical style; run `conformance fmt`", rel)
		}
	}

	want, err := generateDDL(datasets)
	if err != nil {
		return append(problems, err.Error())
	}
	for _, engine := range engines {
		rel := filepath.Join("fixtures", "ddl", engine+".sql")
		got, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil || !bytes.Equal(got, []byte(want[engine])) {
			report("%s: out of date; run `conformance ddl`", rel)
		}
	}
	wantOS, err := generateOpenSearch(datasets)
	if err != nil {
		return append(problems, err.Error())
	}
	gotOS, _ := filepath.Glob(filepath.Join(root, "fixtures", osFixtureDir, "*"))
	for _, path := range gotOS {
		if _, ok := wantOS[filepath.Base(path)]; !ok {
			report("%s: not generated from fixtures/datasets.yaml; run `conformance ddl`", filepath.Join("fixtures", osFixtureDir, filepath.Base(path)))
		}
	}
	for name, content := range wantOS {
		rel := filepath.Join("fixtures", osFixtureDir, name)
		got, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil || !bytes.Equal(got, []byte(content)) {
			report("%s: out of date; run `conformance ddl`", rel)
		}
	}
	return problems
}

// objectTable returns the table name of a type written as object<name>.
func objectTable(typ string) (string, bool) {
	inner, ok := strings.CutPrefix(strings.TrimSpace(typ), "object<")
	if !ok {
		return "", false
	}
	inner, ok = strings.CutSuffix(inner, ">")
	return strings.TrimSpace(inner), ok
}

// checkCase returns what is wrong with one case, beyond what the JSON Schema
// can say. env is the case's environment; datasetIDs holds the ids of every
// dataset.
func checkCase(tc testCase, env environment, datasetIDs map[string]map[int]bool) []string {
	var problems []string
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	claimed := map[string]string{}
	claim := func(dialect, field string) {
		if prev, ok := claimed[dialect]; ok && prev != field {
			report("%s appears under both %s and %s", dialect, prev, field)
		}
		claimed[dialect] = field
	}
	for d := range tc.SQL {
		claim(d, "sql")
	}
	if tc.Params != nil {
		for d := range tc.Params.SQL {
			claim(d, "sql")
		}
	}
	if tc.Error != nil {
		for _, d := range tc.Error.Dialects {
			claim(d, "error")
		}
		// A port without a type checker cannot fail to compile, so it must be
		// able to skip the case.
		if tc.Error.Kind == "compile-error" && !slices.Contains(tc.Requires, "type-check") {
			report("error.kind compile-error needs `requires: [type-check]`")
		}
	}
	for d := range tc.Unsupported {
		claim(d, "unsupported")
	}

	if tc.Rows != nil {
		ids, ok := datasetIDs[tc.Rows.Dataset]
		switch {
		case !ok:
			report("unknown dataset %q", tc.Rows.Dataset)
		case env.Dataset != tc.Rows.Dataset:
			report("rows.dataset %q is not the dataset of env %q", tc.Rows.Dataset, tc.Env)
		default:
			for _, id := range tc.Rows.IDs {
				if !ids[id] {
					report("rows.ids has %d, which is not in dataset %q", id, tc.Rows.Dataset)
				}
			}
		}
		executed := 0
		for _, engine := range rowEngines {
			_, listed := tc.SQL[engine]
			_, excepted := tc.Rows.Except[engine]
			switch {
			case excepted && !listed:
				report("rows.except names %s, which has no sql to execute", engine)
			case listed && !excepted:
				executed++
			}
		}
		if executed == 0 {
			report("rows needs sql on at least one engine that rows.except does not exclude")
		}
	}

	// The rule the suite exists for: text that could be run must be run.
	switch {
	case tc.Rows != nil && tc.Unexecuted != "":
		report("has both rows and unexecuted; a case is executed or it is not")
	case tc.Unexecuted != "" && env.Dataset == "":
		report("unexecuted is for an environment with a dataset; env %q has none", tc.Env)
	case tc.Unexecuted != "" && !tc.executable():
		report("unexecuted is not needed: the case expects no SQL on any engine")
	case tc.Rows == nil && tc.Unexecuted == "" && env.Dataset != "" && tc.executable():
		report("env %q has dataset %q, so the case needs rows, or unexecuted with the reason it cannot be run", tc.Env, env.Dataset)
	}
	return problems
}

// --- fmt ----------------------------------------------------------------------

func formatAll(root string, write bool) error {
	files, err := caseFiles(root)
	if err != nil {
		return err
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		formatted, err := formatCases(data)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if write && !bytes.Equal(formatted, data) {
			if err := os.WriteFile(path, formatted, 0o644); err != nil {
				return err
			}
			fmt.Println("formatted", path)
		}
	}
	return nil
}

// formatCases re-encodes a case file so that every string is written the one
// way that needs no escaping to read.
func formatCases(data []byte) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	restyle(&doc, false)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	out := strings.ReplaceAll(buf.String(), "\n- id:", "\n\n- id:")
	return []byte(out), nil
}

// restyle sets the style of every string value under n. Keys stay plain.
//
// SQL and CEL are full of quotes and backslashes. A literal block scalar
// (|-) shows them exactly as they are, so that is used whenever a value has
// either. Values with leading or trailing white space, or a line break, are
// double-quoted instead, because white space at the end of a block scalar
// line is invisible and editors remove it.
func restyle(n *yaml.Node, isKey bool) {
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			restyle(c, false)
		}
		if n.Kind == yaml.SequenceNode {
			n.Style = 0
			if len(n.Content) == 0 || allShortScalars(n.Content) {
				n.Style = yaml.FlowStyle
			}
		}
	case yaml.MappingNode:
		n.Style = 0
		if len(n.Content) == 2 && n.Content[1].Kind == yaml.ScalarNode && isValueKey(n.Content[0].Value) && n.Content[1].Tag != "!!str" {
			n.Style = yaml.FlowStyle
		}
		for i, c := range n.Content {
			restyle(c, i%2 == 0)
		}
	case yaml.ScalarNode:
		if isKey || n.Tag != "!!str" {
			n.Style = 0
			return
		}
		v := n.Value
		switch {
		case v == "" || v != strings.TrimSpace(v) || strings.ContainsAny(v, "\n\r\t"):
			n.Style = yaml.DoubleQuotedStyle
		case strings.ContainsAny(v, `'"\`):
			n.Style = yaml.LiteralStyle
		case needsQuotes(v):
			n.Style = yaml.SingleQuotedStyle
		default:
			n.Style = 0
		}
	}
}

func isValueKey(k string) bool {
	switch k {
	case "string", "int", "double", "bool", "bytes_hex":
		return true
	}
	return false
}

func allShortScalars(nodes []*yaml.Node) bool {
	for _, n := range nodes {
		if n.Kind != yaml.ScalarNode || len(n.Value) > 30 || strings.ContainsAny(n.Value, `'"\`+"\n") {
			return false
		}
	}
	return true
}

// needsQuotes reports whether a plain scalar holding v would be read back as
// something other than the string v.
func needsQuotes(v string) bool {
	var probe any
	if err := yaml.Unmarshal([]byte("k: "+v), &probe); err != nil {
		return true
	}
	m, ok := probe.(map[string]any)
	if !ok {
		return true
	}
	s, ok := m["k"].(string)
	return !ok || s != v
}

// --- ddl ------------------------------------------------------------------------

func writeDDL(root string, verbose bool) error {
	datasets, err := loadDatasets(root)
	if err != nil {
		return err
	}
	ddl, err := generateDDL(datasets)
	if err != nil {
		return err
	}
	for _, engine := range engines {
		path := filepath.Join(root, "fixtures", "ddl", engine+".sql")
		if err := os.WriteFile(path, []byte(ddl[engine]), 0o644); err != nil {
			return err
		}
		if verbose {
			fmt.Println("wrote", path)
		}
	}
	osFiles, err := generateOpenSearch(datasets)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "fixtures", osFixtureDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	names := make([]string, 0, len(osFiles))
	for name := range osFiles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(osFiles[name]), 0o644); err != nil {
			return err
		}
		if verbose {
			fmt.Println("wrote", path)
		}
	}
	return nil
}
