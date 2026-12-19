package main

import (
	"encoding/json"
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
	if strings.Contains(expected, "strings/starts_with=") {
		t.Error("strings/starts_with excepts opensearch and must not be run")
	}
}
