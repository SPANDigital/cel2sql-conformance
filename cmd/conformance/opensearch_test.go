package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestOpenSearchMapping(t *testing.T) {
	var d dataset
	src := `
columns:
  id: int
  name: string
  when: timestamp
  day: date
  tags: list<string>
  counts: map<string,int>
  doc: jsonb
rows:
  - { id: 1, name: a, when: "2024-01-01T10:00:00Z", day: "2024-01-15", tags: [x, y], counts: { one: 1 },
      doc: { brand: null, n: 2, items: [{ sku: { code: A1 }, qty: 1 }], labels: [p] } }
  - { id: 2, doc: { brand: B, items: [] } }
`
	if err := yaml.Unmarshal([]byte(src), &d); err != nil {
		t.Fatal(err)
	}
	m, err := osMapping(d)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(m)
	got := string(data)
	for _, want := range []string{
		`"dynamic":"strict"`,
		`"name":{"type":"keyword"}`,
		`"when":{"type":"date"}`,
		`"day":{"type":"date","format":"strict_date"}`,
		`"tags":{"type":"keyword"}`,
		`"counts":{"type":"object","properties":{"one":{"type":"long"}}}`,
		`"brand":{"type":"keyword"}`,
		`"n":{"type":"double"}`,
		`"items":{"type":"nested","properties":{"qty":{"type":"double"},"sku":{"type":"object","properties":{"code":{"type":"keyword"}}}}}`,
		`"labels":{"type":"keyword"}`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("mapping %s\nlacks %s", got, want)
		}
	}
}

func TestOpenSearchMappingRejectsMixedTypes(t *testing.T) {
	f := &osField{}
	if err := f.mergeJSON(map[string]any{"k": "s"}, "double"); err != nil {
		t.Fatal(err)
	}
	if err := f.mergeJSON(map[string]any{"k": 1}, "double"); err == nil {
		t.Error("a key that is a string on one row and a number on another must be an error")
	}
}

func TestOpenSearchDocuments(t *testing.T) {
	files, err := generateOpenSearch(map[string]dataset{"t": mustDataset(t, `
columns:
  id: int
  data: bytes
  x: double
rows:
  - { id: 7, data: "00ff", x: 2 }
  - { id: 8 }
`)})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"index":{"_id":"7","_index":"t"}}
{"data":"AP8=","id":7,"x":2}
{"index":{"_id":"8","_index":"t"}}
{"id":8}
`
	if got := files["t.ndjson"]; got != want {
		t.Errorf("bulk body\n%s\nwant\n%s", got, want)
	}
}

// A row's `opensearch` key gives the document, and the mapping, another
// value for a JSON column, where the row's own would not map.
func TestOpenSearchRowOverride(t *testing.T) {
	files, err := generateOpenSearch(map[string]dataset{"t": mustDataset(t, `
columns:
  id: int
  j: jsonb
rows:
  - { id: 1, j: { a: { b: x } } }
  - { id: 2, j: { a: 5 }, opensearch: { j: {} } }
`)})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"index":{"_id":"1","_index":"t"}}
{"id":1,"j":{"a":{"b":"x"}}}
{"index":{"_id":"2","_index":"t"}}
{"id":2,"j":{}}
`
	if got := files["t.ndjson"]; got != want {
		t.Errorf("bulk body\n%s\nwant\n%s", got, want)
	}
	if !strings.Contains(files["t.json"], `"b": {`) {
		t.Errorf("mapping lost the object a.b:\n%s", files["t.json"])
	}
}

func mustDataset(t *testing.T, src string) dataset {
	t.Helper()
	var d dataset
	if err := yaml.Unmarshal([]byte(src), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// The script for OpenSearch is one request per line, and `expected
// opensearch` one line per request.
func TestSelfcheckOpenSearch(t *testing.T) {
	script, err := selfcheck("../..", "opensearch", false)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := selfcheck("../..", "opensearch", true)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(script, "\n"), "\n")
	want := strings.Split(strings.TrimSuffix(expected, "\n"), "\n")
	if len(lines) != len(want) {
		t.Fatalf("the script has %d requests and %d expected lines", len(lines), len(want))
	}
	params := 0
	for i, line := range lines {
		var c osCheck
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		if !strings.HasPrefix(want[i], c.Label+"=") {
			t.Errorf("request %d is %q, expected line is %q", i+1, c.Label, want[i])
		}
		if !strings.HasPrefix(c.Query, "SELECT id FROM ") {
			t.Errorf("%s: query %q", c.Label, c.Query)
		}
		if c.Params != nil {
			params++
		}
	}
	if params == 0 {
		t.Error("no parameterized request")
	}
	// It excepts MySQL from its rows, and not OpenSearch.
	if !strings.Contains(expected, "comprehensions/exists_starts_with_element=") {
		t.Error("comprehensions/exists_starts_with_element is not run on OpenSearch")
	}
}

// The current engine explains a query with its plan under "root"; the legacy
// engine with the search request it would send.
func TestOnCurrentEngine(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_plugins/_sql/_explain" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "IS TRUE") {
			io.WriteString(w, `{"from":0,"size":200,"query":{"bool":{}}}`)
			return
		}
		io.WriteString(w, `{"root":{"name":"ProjectOperator","children":[]}}`)
	}))
	defer srv.Close()
	for query, want := range map[string]bool{
		"SELECT id FROM people AS people WHERE active = true":  true,
		"SELECT id FROM people AS people WHERE active IS TRUE": false,
	} {
		got, err := onCurrentEngine(srv.Client(), srv.URL, osCheck{Query: query})
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: on the current engine %v, want %v", query, got, want)
		}
	}
}

func TestOpenSearchRowOverrideRejected(t *testing.T) {
	for name, body := range map[string]string{
		"not a JSON column": `
columns:
  id: int
  j: jsonb
rows:
  - { id: 1, j: { a: 5 }, opensearch: { id: 7 } }
`,
		"unknown column": `
columns:
  id: int
  j: jsonb
rows:
  - { id: 1, j: { a: 5 }, opensearch: { k: {} } }
`,
		"not a map": `
columns:
  id: int
  j: jsonb
rows:
  - { id: 1, j: { a: 5 }, opensearch: [j] }
`,
	} {
		t.Run(name, func(t *testing.T) {
			datasets := map[string]dataset{"t": mustDataset(t, body)}
			if problems := osOverrideProblems(datasets); len(problems) != 1 {
				t.Errorf("problems = %q, want one", problems)
			}
			if _, err := generateOpenSearch(datasets); err == nil {
				t.Error("generateOpenSearch accepted the override")
			}
		})
	}
}

func TestWriteDDLRejectsBadOverride(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "fixtures", "ddl"), 0o755); err != nil {
		t.Fatal(err)
	}
	data := `t:
  columns:
    id: int
    j: jsonb
  rows:
    - { id: 1, j: { a: 5 }, opensearch: { id: 7 } }
`
	if err := os.WriteFile(filepath.Join(root, "fixtures", "datasets.yaml"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	err := writeDDL(root, false)
	if err == nil || !strings.Contains(err.Error(), `replaces "id"`) {
		t.Fatalf("writeDDL error = %v, want the override refused", err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "fixtures", "ddl"))
	if len(entries) != 0 {
		t.Errorf("writeDDL wrote %d files before refusing", len(entries))
	}
	if _, err := os.Stat(filepath.Join(root, "fixtures", osFixtureDir)); err == nil {
		t.Error("writeDDL created the OpenSearch fixtures before refusing")
	}
}
