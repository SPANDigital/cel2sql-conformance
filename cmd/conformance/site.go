package main

import (
	"bytes"
	"embed"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"gopkg.in/yaml.v3"
)

// suiteRepo is where the suite lives on GitHub. Links to files that are not
// pages of the site go there.
const suiteRepo = "https://github.com/SPANDigital/cel2sql-conformance"

//go:embed site
var siteFiles embed.FS

// siteCommand runs `conformance site [-out dir] [-offline]`.
func siteCommand(root string, args []string) error {
	flags := flag.NewFlagSet("site", flag.ContinueOnError)
	out := flags.String("out", filepath.Join(root, "_site"), "directory to write the site to")
	offline := flags.Bool("offline", false, "do not fetch the implementations' gaps.yaml; show their status as unknown")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("site: unexpected argument %q", flags.Arg(0))
	}
	var fetch fetcher
	if !*offline {
		fetch = fetchGitHub
	}
	if err := buildSite(root, *out, fetch, suiteVersion(root), time.Now()); err != nil {
		return err
	}
	fmt.Println("wrote", *out)
	return nil
}

// suiteVersion is the latest tag reachable from HEAD, or "main".
func suiteVersion(root string) string {
	cmd := exec.Command("git", "describe", "--tags", "--abbrev=0")
	cmd.Dir = root
	out, err := cmd.Output()
	if v := strings.TrimSpace(string(out)); err == nil && v != "" {
		return v
	}
	return "main"
}

// buildSite writes the website to out. fetch reads the implementations'
// files; when it is nil, or fails for one implementation, that
// implementation's status is unknown and the build goes on.
func buildSite(root, out string, fetch fetcher, version string, now time.Time) error {
	ports, err := readPorts(root)
	if err != nil {
		return err
	}
	for i := range ports {
		p := &ports[i]
		if fetch == nil {
			p.unavailable = true
			continue
		}
		if err := p.load(fetch); err != nil {
			fmt.Fprintf(os.Stderr, "site: %s: %v; its status is shown as unknown\n", p.Name, err)
			*p = port{Name: p.Name, Repo: p.Repo, Branch: p.Branch, Dialects: p.Dialects, Capabilities: p.Capabilities, unavailable: true}
		}
	}
	cases, err := loadSuite(root)
	if err != nil {
		return err
	}
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		return err
	}
	spec, err := os.ReadFile(filepath.Join(root, "SPEC.md"))
	if err != nil {
		return err
	}

	site := newSiteData(analyseParity(ports, cases), version, now)
	readmeHTML, _, err := renderMarkdown(readme, true)
	if err != nil {
		return fmt.Errorf("README.md: %w", err)
	}
	specHTML, toc, err := renderMarkdown(spec, false)
	if err != nil {
		return fmt.Errorf("SPEC.md: %w", err)
	}

	tmpl, err := template.New("").ParseFS(siteFiles, "site/*.html")
	if err != nil {
		return err
	}
	render := func(name string, page page) error {
		page.Site = site
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, page.Template, page); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return writeFile(filepath.Join(out, filepath.FromSlash(name)), buf.Bytes())
	}

	pages := []struct {
		name string
		page page
	}{
		{"index.html", page{Template: "home.html", Title: "", Nav: "home", HTML: readmeHTML}},
		{"cases.html", page{Template: "cases.html", Title: "All cases", Nav: "cases"}},
		{"parity.html", page{Template: "parity.html", Title: "Parity", Nav: "parity"}},
		{"spec.html", page{Template: "spec.html", Title: "Specification", Nav: "spec", HTML: specHTML, TOC: toc}},
	}
	for _, g := range site.Groups {
		pages = append(pages, struct {
			name string
			page page
		}{g.File, page{Template: "category.html", Title: g.Name, Nav: "cases", Root: "../", Group: g}})
	}
	for _, p := range pages {
		if err := render(p.name, p.page); err != nil {
			return err
		}
	}
	for _, asset := range []string{"style.css", "filter.js"} {
		data, err := fs.ReadFile(siteFiles, "site/"+asset)
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(out, asset), data); err != nil {
			return err
		}
	}
	return nil
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// --- what the templates see ---------------------------------------------------

// page is the data for one HTML page.
type page struct {
	Template string
	Title    string
	Nav      string // the active navigation link
	Root     string // the relative path from the page to the site root
	Site     *siteData
	Group    *siteGroup
	HTML     template.HTML // rendered Markdown
	TOC      []tocEntry
}

type siteData struct {
	Version     string
	Generated   string
	Ports       []sitePort
	AnyUnknown  bool
	Groups      []*siteGroup
	Cases       []*siteCase
	Dialects    []string
	Statuses    []statusOption
	UnitCount   int
	ByDialect   []dialectRow
	NotPassing  []parityGroupView
	Shared      []sharedView
	Unmatched   []unmatchedView
	SuiteRepo   string
	CaseCount   int
	Unavailable []string
}

type sitePort struct {
	Name, Slug, RepoURL, GapsURL string
	Version                      string
	VersionIsHash                bool
	Unavailable                  bool
	GapCount                     int
	Pass, Gap, NoCap, NoDialect  int
	Unknown, Units, Percent      int
}

type siteGroup struct {
	Name    string
	File    string // relative to the site root
	YAMLURL string
	Cases   []*siteCase
}

type siteCase struct {
	ID, Group, Href string
	Anchor          string // "#" + ID
	Note, CEL, Env  string
	Requires        []string
	SQL             []sqlBlock
	ParamSQL        []sqlBlock
	HasParams       bool
	Values          []paramValue
	Error           *caseError
	Unsupported     []dialectReason
	Rows            *caseRows
	Unexecuted      string
	StatusDialects  []string
	Status          []statusRow // one per port
	Gaps            []gapNote
	Summary         []portSummary
	Units           string // tokens for the filter: port:dialect:status
}

type sqlBlock struct {
	Dialects []string
	SQL      string
}

type paramValue struct{ Type, Value string }

type caseError struct {
	Kind     string
	Dialects []string
}

type caseRows struct {
	Dataset string
	IDs     []int
	Except  []dialectReason
}

type dialectReason struct{ Dialect, Reason string }

type statusRow struct {
	Port   string
	Badges []badge // one per dialect in StatusDialects
}

type badge struct {
	Class, Label, Title, URL string
}

type gapNote struct {
	Port, Dialects, Reason, Issue, URL string
}

type portSummary struct {
	Port   string
	Counts []badgeCount
}

type badgeCount struct {
	Class, Label string
	N            int
}

type statusOption struct{ Value, Label string }

type dialectRow struct {
	Dialect string
	Units   int
	Cells   []string
}

type parityGroupView struct {
	Name string
	Rows []parityRowView
}

type parityRowView struct {
	ID, Href string
	Cells    []badge
}

type sharedView struct {
	ID, Href, Dialects string
}

type unmatchedView struct{ Port, ID string }

type tocEntry struct {
	Level            int
	ID, Anchor, Text string
}

var statusOrder = []status{passes, gapped, noCapability, noDialect, unknown}

func (s status) class() string {
	switch s {
	case passes:
		return "pass"
	case gapped:
		return "gap"
	case noCapability:
		return "nocap"
	case noDialect:
		return "nodialect"
	case unknown:
		return "unknown"
	}
	return ""
}

func (s status) label() string {
	switch s {
	case passes:
		return "pass"
	case gapped:
		return "gap"
	case noCapability:
		return "no capability"
	case noDialect:
		return "no dialect"
	case unknown:
		return "unknown"
	}
	return ""
}

func slug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func newSiteData(r parityReport, version string, now time.Time) *siteData {
	site := &siteData{
		Version:   version,
		Generated: now.UTC().Format("2006-01-02"),
		Dialects:  dialects,
		UnitCount: r.unitCount,
		SuiteRepo: suiteRepo,
		CaseCount: len(r.cases),
	}
	for _, s := range statusOrder {
		site.Statuses = append(site.Statuses, statusOption{s.class(), s.label()})
	}
	for i, p := range r.ports {
		t := r.totals[i]
		label, isHash := versionLabel(p.version, "")
		if p.unavailable {
			label = "unknown"
			site.AnyUnknown = true
			site.Unavailable = append(site.Unavailable, p.Name)
		}
		site.Ports = append(site.Ports, sitePort{
			Name: p.Name, Slug: slug(p.Name),
			RepoURL: "https://github.com/" + p.Repo, GapsURL: p.gapsURL(0),
			Version: label, VersionIsHash: isHash, Unavailable: p.unavailable,
			GapCount: len(p.gaps),
			Pass:     t.pass, Gap: t.gap, NoCap: t.noCap, NoDialect: t.noDialect, Unknown: t.unknown,
			Units: t.units(), Percent: percent(t.pass, t.units()),
		})
	}

	groups := map[string]*siteGroup{}
	for _, c := range r.cases {
		g, ok := groups[c.group]
		if !ok {
			g = &siteGroup{
				Name:    c.group,
				File:    "cases/" + c.group + ".html",
				YAMLURL: suiteRepo + "/blob/main/cases/" + c.group + ".yaml",
			}
			groups[c.group] = g
			site.Groups = append(site.Groups, g)
		}
		sc := newSiteCase(c, r.ports)
		g.Cases = append(g.Cases, sc)
		site.Cases = append(site.Cases, sc)
	}
	href := func(id string) string {
		group, _, _ := strings.Cut(id, "/")
		return "cases/" + group + ".html#" + id
	}

	for _, d := range dialects {
		row := dialectRow{Dialect: d, Units: r.dialectUnits[d]}
		for i, p := range r.ports {
			switch {
			case !slices.Contains(p.Dialects, d):
				row.Cells = append(row.Cells, "-")
			case p.unavailable:
				row.Cells = append(row.Cells, "unknown")
			default:
				row.Cells = append(row.Cells, strconv.Itoa(r.perDialect[i][d].pass))
			}
		}
		site.ByDialect = append(site.ByDialect, row)
	}
	for _, g := range r.groups {
		view := parityGroupView{Name: g.name}
		for _, row := range g.rows {
			rv := parityRowView{ID: row.c.ID, Href: href(row.c.ID)}
			for i, cell := range row.cells {
				p := r.ports[i]
				var b badge
				switch {
				case len(cell.missing) > 0:
					b = badge{Class: "nocap", Label: "no " + strings.Join(cell.missing, ", ")}
				case len(cell.gaps) > 0:
					b = badge{Class: "gap", Label: strings.Join(cell.gaps, ", "), URL: p.gapsURL(firstGapLine(p, row.c.ID))}
				case p.unavailable:
					b = badge{Class: "unknown", Label: "unknown"}
				default:
					b = badge{Class: "pass", Label: "pass"}
				}
				rv.Cells = append(rv.Cells, b)
			}
			view.Rows = append(view.Rows, rv)
		}
		site.NotPassing = append(site.NotPassing, view)
	}
	for _, s := range r.shared {
		site.Shared = append(site.Shared, sharedView{ID: s.id, Href: href(s.id), Dialects: strings.Join(s.dialects, ", ")})
	}
	for _, u := range r.unmatched {
		site.Unmatched = append(site.Unmatched, unmatchedView{Port: u.port, ID: u.id})
	}
	return site
}

func firstGapLine(p port, id string) int {
	for _, g := range p.gaps {
		if g.ID == id {
			return g.line
		}
	}
	return 0
}

func newSiteCase(c suiteCase, ports []port) *siteCase {
	sc := &siteCase{
		ID:     c.ID,
		Anchor: "#" + c.ID,
		Group:  c.group,
		Href:   "cases/" + c.group + ".html#" + c.ID,
		Note:   c.Note,
		CEL:    c.CEL,
		Env:    c.Env,
		SQL:    groupSQL(c.SQL),
	}
	for _, need := range c.requires {
		if !slices.Contains(sc.Requires, need) {
			sc.Requires = append(sc.Requires, need)
		}
	}
	if c.Params != nil {
		sc.HasParams = true
		sc.ParamSQL = groupSQL(c.Params.SQL)
		for _, v := range c.Params.Values {
			if v.Kind == yaml.MappingNode && len(v.Content) == 2 {
				sc.Values = append(sc.Values, paramValue{Type: v.Content[0].Value, Value: v.Content[1].Value})
			}
		}
	}
	if c.Error != nil {
		sc.Error = &caseError{Kind: c.Error.Kind, Dialects: c.Error.Dialects}
	}
	sc.Unsupported = dialectReasons(c.Unsupported)
	if c.Rows != nil {
		sc.Rows = &caseRows{Dataset: c.Rows.Dataset, IDs: c.Rows.IDs, Except: dialectReasons(c.Rows.Except)}
	}
	sc.Unexecuted = c.Unexecuted

	for _, d := range dialects {
		if c.asserted(d) {
			sc.StatusDialects = append(sc.StatusDialects, d)
		}
	}
	var units []string
	for _, p := range ports {
		row := statusRow{Port: p.Name}
		counts := map[status]int{}
		for _, d := range sc.StatusDialects {
			s := p.status(c, d)
			counts[s]++
			units = append(units, slug(p.Name)+":"+d+":"+s.class())
			b := badge{Class: s.class(), Label: s.label(), URL: p.gapsURL(0)}
			b.Title = fmt.Sprintf("%s on %s: %s", p.Name, d, s.label())
			switch s {
			case gapped:
				g := p.gap(c.ID, d)
				b.URL = p.gapsURL(g.line)
				if g.Reason != "" {
					b.Title += ". " + strings.TrimSpace(g.Reason)
				}
			case noCapability:
				b.Title += ": lacks " + strings.Join(p.missingCapabilities(c), ", ")
			case unknown:
				b.Title += ": its gaps.yaml could not be read"
			}
			row.Badges = append(row.Badges, b)
		}
		sc.Status = append(sc.Status, row)
		summary := portSummary{Port: p.Name}
		for _, s := range statusOrder {
			if counts[s] > 0 {
				summary.Counts = append(summary.Counts, badgeCount{Class: s.class(), Label: s.label(), N: counts[s]})
			}
		}
		sc.Summary = append(sc.Summary, summary)
		for _, g := range p.gaps {
			if g.ID != c.ID {
				continue
			}
			ds := "all dialects"
			if len(g.Dialects) > 0 {
				ds = strings.Join(g.Dialects, ", ")
			}
			sc.Gaps = append(sc.Gaps, gapNote{Port: p.Name, Dialects: ds, Reason: strings.TrimSpace(g.Reason), Issue: g.Issue, URL: p.gapsURL(g.line)})
		}
	}
	sc.Units = strings.Join(units, " ")
	return sc
}

// groupSQL lists SQL by dialect in the suite's dialect order, putting
// dialects that expect the same text together.
func groupSQL(byDialect map[string]string) []sqlBlock {
	var blocks []sqlBlock
	for _, d := range dialects {
		sql, ok := byDialect[d]
		if !ok {
			continue
		}
		i := slices.IndexFunc(blocks, func(b sqlBlock) bool { return b.SQL == sql })
		if i < 0 {
			blocks = append(blocks, sqlBlock{SQL: sql})
			i = len(blocks) - 1
		}
		blocks[i].Dialects = append(blocks[i].Dialects, d)
	}
	return blocks
}

func dialectReasons(m map[string]string) []dialectReason {
	var out []dialectReason
	for _, d := range dialects {
		if reason, ok := m[d]; ok {
			out = append(out, dialectReason{d, reason})
		}
	}
	return out
}

// --- Markdown -----------------------------------------------------------------

// renderMarkdown converts README.md or SPEC.md to HTML. Links to SPEC.md,
// PARITY.md and README.md become links to the matching page; links to other
// files in the repository go to GitHub. dropTitle removes a leading level 1
// heading. The table of contents lists the level 2 and 3 headings.
func renderMarkdown(src []byte, dropTitle bool) (template.HTML, []tocEntry, error) {
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	)
	doc := md.Parser().Parse(text.NewReader(src))
	if first := doc.FirstChild(); dropTitle && first != nil {
		if h, ok := first.(*ast.Heading); ok && h.Level == 1 {
			doc.RemoveChild(doc, first)
		}
	}
	var toc []tocEntry
	err := ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link:
			n.Destination = []byte(rewriteLink(string(n.Destination)))
		case *ast.Heading:
			if n.Level == 2 || n.Level == 3 {
				if id, ok := n.AttributeString("id"); ok {
					if b, ok := id.([]byte); ok {
						toc = append(toc, tocEntry{Level: n.Level, ID: string(b), Anchor: "#" + string(b), Text: nodeText(n, src)})
					}
				}
			}
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return "", nil, err
	}
	var buf bytes.Buffer
	if err := md.Renderer().Render(&buf, src, doc); err != nil {
		return "", nil, err
	}
	// The source is this repository's own documentation, and goldmark
	// drops raw HTML from it.
	return template.HTML(buf.String()), toc, nil
}

func nodeText(n ast.Node, src []byte) string {
	var b strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch c := c.(type) {
		case *ast.Text:
			b.Write(c.Segment.Value(src))
		case *ast.String:
			b.Write(c.Value)
		default:
			b.WriteString(nodeText(c, src))
		}
	}
	return b.String()
}

func rewriteLink(dest string) string {
	if dest == "" || strings.HasPrefix(dest, "#") || strings.HasPrefix(dest, "/") || strings.Contains(dest, ":") {
		return dest
	}
	path, frag, hasFrag := strings.Cut(dest, "#")
	path = strings.TrimPrefix(path, "./")
	pages := map[string]string{"SPEC.md": "spec.html", "PARITY.md": "parity.html", "README.md": "index.html"}
	target, ok := pages[path]
	if !ok {
		target = suiteRepo + "/blob/main/" + path
	}
	if hasFrag {
		target += "#" + frag
	}
	return target
}
