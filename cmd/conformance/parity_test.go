package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSuite builds a two-case suite and a ports.yaml with two
// implementations in a temporary directory.
func writeSuite(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"environments.yaml": "default:\n  variables:\n    name: string\ndates:\n  requires: [sql-date-types]\n  variables:\n    name: string\n",
		"cases/basic.yaml": "- id: basic/eq\n  cel: x\n  env: default\n  sql:\n    postgresql: a\n    mysql: b\n" +
			"- id: basic/date\n  cel: y\n  env: dates\n  sql:\n    postgresql: c\n",
		"ports.yaml": "- name: One\n  repo: o/one\n  branch: main\n  dialects: [postgresql, mysql]\n  capabilities: [sql-date-types]\n" +
			"- name: Two\n  repo: o/two\n  branch: main\n  dialects: [postgresql]\n  capabilities: []\n",
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func fakeFetch(gaps map[string]string) fetcher {
	return func(p port, path string) ([]byte, error) {
		switch path {
		case "conformance/VERSION":
			return []byte("v9.9.9\n"), nil
		case "conformance/gaps.yaml":
			return []byte(gaps[p.Name]), nil
		}
		return nil, fmt.Errorf("unexpected path %s", path)
	}
}

func TestParityCountsEachKindOfUnit(t *testing.T) {
	root := writeSuite(t)
	out, err := parity(root, fakeFetch(map[string]string{
		"One": "- id: basic/eq\n  dialects: [mysql]\n  reason: r\n",
		"Two": "- id: basic/eq\n  reason: r\n",
	}), "")
	if err != nil {
		t.Fatal(err)
	}
	// Three units: basic/eq on postgresql and mysql, basic/date on postgresql.
	// One: passes two, one gap. Two: one gap, no mysql, no sql-date-types.
	for _, want := range []string{
		"| [One](https://github.com/o/one) | v9.9.9 | 2 | 1 | 0 | 0 | 67% |",
		"| [Two](https://github.com/o/two) | v9.9.9 | 0 | 1 | 1 | 1 | 0% |",
		"The suite has 2 cases and 3 units.",
		"| postgresql | 2 | 2 | 0 |",
		"| mysql | 1 | 0 | - |",
		"| `basic/eq` | mysql | postgresql |",
		"| `basic/date` |  | no sql-date-types |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// The two gaps on basic/eq are on different dialects, so it is not shared.
	if !strings.Contains(out, "## Gaps every implementation has\n\nNone.") {
		t.Errorf("basic/eq must not be reported as shared:\n%s", out)
	}
}

func TestParityReportsSharedGapsOnACommonDialect(t *testing.T) {
	root := writeSuite(t)
	out, err := parity(root, fakeFetch(map[string]string{
		"One": "- id: basic/eq\n  reason: r\n",
		"Two": "- id: basic/eq\n  dialects: [postgresql]\n  reason: r\n",
	}), "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "- `basic/eq` on postgresql\n") {
		t.Errorf("want basic/eq shared on postgresql:\n%s", out)
	}
}

func TestParityFlagsEntriesThatMatchNothing(t *testing.T) {
	root := writeSuite(t)
	out, err := parity(root, fakeFetch(map[string]string{
		"One": "- id: basic/gone\n  reason: r\n",
		"Two": "[]\n",
	}), "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "One lists `basic/gone`, which is not a case in this version of the suite.") {
		t.Errorf("want the unknown entry reported:\n%s", out)
	}
}
