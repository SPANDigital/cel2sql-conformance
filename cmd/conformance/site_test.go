package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hostile is text that would be markup, or would end the attribute it sits
// in, if it were not escaped.
const hostile = `"><script>alert(1)</script><img src=x onerror=alert(2)>' OR 1=1 --`

// writeSiteSuite extends writeSuite with a hostile case and the two
// Markdown files the site renders.
func writeSiteSuite(t *testing.T) string {
	t.Helper()
	root := writeSuite(t)
	files := map[string]string{
		"cases/escaping.yaml": "- id: escaping/hostile\n" +
			"  note: " + yamlQuote("note "+hostile) + "\n" +
			"  cel: " + yamlQuote("name == "+hostile) + "\n" +
			"  env: default\n" +
			"  sql:\n" +
			"    postgresql: " + yamlQuote("name = '"+hostile+"'") + "\n" +
			"    mysql: " + yamlQuote("name = '"+hostile+"'") + "\n" +
			"  params:\n" +
			"    sql:\n      postgresql: name = $1\n" +
			"    values:\n      - string: " + yamlQuote(hostile) + "\n" +
			"  rows:\n    dataset: people\n    ids: [4]\n",
		"README.md": "# Title\n\nSee [the spec](SPEC.md#capabilities), [parity](PARITY.md) and [the schema](schema/cases.schema.json).\n",
		"SPEC.md":   "# Spec\n\n## Capabilities\n\nText.\n\n### `sql`\n\nMore.\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func yamlQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func buildTestSite(t *testing.T, fetch fetcher) string {
	t.Helper()
	root := writeSiteSuite(t)
	out := filepath.Join(t.TempDir(), "site")
	if err := buildSite(root, out, fetch, "v1.2.3", time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	return out
}

func readSite(t *testing.T, out, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSiteEscapesHostileStrings(t *testing.T) {
	out := buildTestSite(t, fakeFetch(map[string]string{
		"One": "- id: escaping/hostile\n  dialects: [mysql]\n  reason: " + yamlQuote(hostile) + "\n",
		"Two": "[]\n",
	}))
	for _, name := range []string{"cases/escaping.html", "cases.html", "parity.html", "index.html"} {
		page := readSite(t, out, name)
		for _, raw := range []string{"<script>alert", "<img src=x", "onerror=alert(2)>"} {
			if strings.Contains(page, raw) {
				t.Errorf("%s contains unescaped %q", name, raw)
			}
		}
	}
	page := readSite(t, out, "cases/escaping.html")
	for _, want := range []string{
		// CEL, SQL, a parameter value and the note, escaped.
		"<code>name == &#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;&lt;img src=x onerror=alert(2)&gt;&#39; OR 1=1 --</code>",
		"<code>name = &#39;&#34;&gt;&lt;script&gt;",
		`<span class="type">string</span> <code class="value">&#34;&gt;&lt;script&gt;`,
		`<p class="note">note &#34;&gt;&lt;script&gt;`,
		// The gap reason ends up in an attribute.
		`title="One on mysql: gap. &#34;&gt;&lt;script&gt;`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("escaping.html: missing %q", want)
		}
	}
}

func TestSiteAnchorsAndBadges(t *testing.T) {
	out := buildTestSite(t, fakeFetch(map[string]string{
		"One": "# comment\n- id: basic/eq\n  reason: r\n- id: escaping/hostile\n  dialects: [mysql]\n  reason: r\n",
		"Two": "[]\n",
	}))
	page := readSite(t, out, "cases/escaping.html")
	for _, want := range []string{
		`<article class="case" id="escaping/hostile">`,
		`<a href="#escaping/hostile">escaping/hostile</a>`,
		`<link rel="stylesheet" href="../style.css">`,
		// Status, rows: One, Two; columns: postgresql, mysql.
		`<tr><th scope="row">One</th>` +
			`<td><a class="badge pass" href="https://github.com/o/one/blob/main/conformance/gaps.yaml" title="One on postgresql: pass">pass</a></td>` +
			`<td><a class="badge gap" href="https://github.com/o/one/blob/main/conformance/gaps.yaml#L4" title="One on mysql: gap. r">gap</a></td></tr>`,
		`<tr><th scope="row">Two</th>` +
			`<td><a class="badge pass" href="https://github.com/o/two/blob/main/conformance/gaps.yaml" title="Two on postgresql: pass">pass</a></td>` +
			`<td><a class="badge nodialect" href="https://github.com/o/two/blob/main/conformance/gaps.yaml" title="Two on mysql: no dialect">no dialect</a></td></tr>`,
		"Suite version <strong>v1.2.3</strong> · generated 2026-12-18",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("escaping.html: missing %q", want)
		}
	}

	index := readSite(t, out, "cases.html")
	for _, id := range []string{"basic/eq", "basic/date", "escaping/hostile"} {
		group, _, _ := strings.Cut(id, "/")
		want := fmt.Sprintf(`href="cases/%s.html#%s"`, group, id)
		if !strings.Contains(index, want) {
			t.Errorf("cases.html: missing %q", want)
		}
	}
	if !strings.Contains(index, `data-units="one:postgresql:pass one:mysql:gap two:postgresql:pass two:mysql:nodialect"`) {
		t.Errorf("cases.html: wrong filter tokens for escaping/hostile")
	}

	basic := readSite(t, out, "cases/basic.html")
	if !strings.Contains(basic, `title="Two on postgresql: no capability: lacks sql-date-types">no capability</a>`) {
		t.Errorf("basic.html: want a no-capability badge for Two on basic/date")
	}
}

func TestSiteMarksUnreadablePortsUnknown(t *testing.T) {
	failing := func(p port, path string) ([]byte, error) {
		if p.Name == "Two" {
			return nil, fmt.Errorf("network down")
		}
		return fakeFetch(map[string]string{"One": "[]\n"})(p, path)
	}
	out := buildTestSite(t, failing)
	page := readSite(t, out, "cases/escaping.html")
	if !strings.Contains(page, `<a class="badge unknown" href="https://github.com/o/two/blob/main/conformance/gaps.yaml" title="Two on postgresql: unknown: its gaps.yaml could not be read">unknown</a>`) {
		t.Errorf("want Two unknown on postgresql")
	}
	if !strings.Contains(page, `title="One on postgresql: pass"`) {
		t.Errorf("want One to pass")
	}
	if !strings.Contains(page, "The gap lists of Two could not be read") {
		t.Errorf("want a notice naming Two")
	}

	offline := buildTestSite(t, nil)
	if strings.Contains(readSite(t, offline, "cases/escaping.html"), "badge pass") {
		t.Errorf("offline: no implementation can be known to pass")
	}
}

func TestSiteRewritesMarkdownLinks(t *testing.T) {
	out := buildTestSite(t, nil)
	home := readSite(t, out, "index.html")
	for _, want := range []string{
		`<a href="spec.html#capabilities">the spec</a>`,
		`<a href="parity.html">parity</a>`,
		`<a href="https://github.com/SPANDigital/cel2sql-conformance/blob/main/schema/cases.schema.json">the schema</a>`,
	} {
		if !strings.Contains(home, want) {
			t.Errorf("index.html: missing %q", want)
		}
	}
	if strings.Contains(home, "<h1>Title</h1>") {
		t.Errorf("index.html: the README's title must be dropped")
	}
	spec := readSite(t, out, "spec.html")
	for _, want := range []string{
		`<h2 id="capabilities">Capabilities</h2>`,
		`<li class="toc-2"><a href="#capabilities">Capabilities</a></li>`,
		`<li class="toc-3"><a href="#sql">sql</a></li>`,
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("spec.html: missing %q", want)
		}
	}
}
