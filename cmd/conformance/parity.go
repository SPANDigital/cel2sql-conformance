package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// A port is one implementation listed in ports.yaml.
type port struct {
	Name         string   `yaml:"name"`
	Repo         string   `yaml:"repo"`
	Branch       string   `yaml:"branch"`
	Dialects     []string `yaml:"dialects"`
	Capabilities []string `yaml:"capabilities"`

	// Read from the port's repository.
	version string
	gaps    []gap

	// unavailable is set when the port's files could not be read, or were
	// not fetched. Its units that it could run are then reported as unknown.
	unavailable bool
}

type gap struct {
	ID       string   `yaml:"id"`
	Dialects []string `yaml:"dialects"`
	Reason   string   `yaml:"reason"`
	Issue    string   `yaml:"issue"`

	line int // line of the entry in gaps.yaml, or 0
}

// status is what one implementation does with one case on one dialect.
type status int

const (
	notAsserted  status = iota // the suite expects nothing on this dialect
	noDialect                  // the implementation does not have the dialect
	noCapability               // the case needs a capability it lacks
	gapped                     // listed in its gaps.yaml
	passes
	unknown // the port's gaps.yaml could not be read
)

// fetcher returns the contents of a file in a port's repository.
type fetcher func(p port, path string) ([]byte, error)

func fetchGitHub(p port, path string) ([]byte, error) {
	url := fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s", p.Repo, p.Branch, path)
	client := http.Client{Timeout: 30 * time.Second}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		resp, err := client.Get(url)
		if err != nil {
			lastErr = err
			continue
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s: %s", url, resp.Status)
		}
		return body, nil
	}
	return nil, fmt.Errorf("%s: %w", url, lastErr)
}

func loadPorts(root string, fetch fetcher) ([]port, error) {
	ports, err := readPorts(root)
	if err != nil {
		return nil, err
	}
	for i := range ports {
		if err := ports[i].load(fetch); err != nil {
			return nil, err
		}
	}
	return ports, nil
}

// readPorts reads ports.yaml without fetching anything.
func readPorts(root string) ([]port, error) {
	var ports []port
	if err := loadYAML(filepath.Join(root, "ports.yaml"), &ports); err != nil {
		return nil, fmt.Errorf("ports.yaml: %w", err)
	}
	return ports, nil
}

// load reads the port's VERSION and gaps.yaml from its repository.
func (p *port) load(fetch fetcher) error {
	version, err := fetch(*p, "conformance/VERSION")
	if err != nil {
		return err
	}
	p.version = strings.TrimSpace(string(version))
	data, err := fetch(*p, "conformance/gaps.yaml")
	if err != nil {
		return err
	}
	if err := yaml.Unmarshal(data, &p.gaps); err != nil {
		return fmt.Errorf("%s conformance/gaps.yaml: %w", p.Repo, err)
	}
	// Remember where each entry starts, so a link can point at it.
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) == nil && len(doc.Content) == 1 && len(doc.Content[0].Content) == len(p.gaps) {
		for i, n := range doc.Content[0].Content {
			p.gaps[i].line = n.Line
		}
	}
	return nil
}

type suiteCase struct {
	testCase
	group    string
	requires []string // the case's own, plus its environment's
}

func loadSuite(root string) ([]suiteCase, error) {
	var envs map[string]environment
	if err := loadYAML(filepath.Join(root, "environments.yaml"), &envs); err != nil {
		return nil, err
	}
	files, err := caseFiles(root)
	if err != nil {
		return nil, err
	}
	var all []suiteCase
	for _, path := range files {
		var cases []testCase
		if err := loadYAML(path, &cases); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		group := strings.TrimSuffix(filepath.Base(path), ".yaml")
		for _, tc := range cases {
			requires := append(slices.Clone(tc.Requires), envs[tc.Env].Requires...)
			all = append(all, suiteCase{testCase: tc, group: group, requires: requires})
		}
	}
	return all, nil
}

// asserted reports whether the suite expects anything of the case on the
// dialect: SQL text, parameterized SQL, or an error.
func (c suiteCase) asserted(dialect string) bool {
	if _, ok := c.SQL[dialect]; ok {
		return true
	}
	if c.Params != nil {
		if _, ok := c.Params.SQL[dialect]; ok {
			return true
		}
	}
	return c.Error != nil && slices.Contains(c.Error.Dialects, dialect)
}

func (p port) status(c suiteCase, dialect string) status {
	if !c.asserted(dialect) {
		return notAsserted
	}
	if !slices.Contains(p.Dialects, dialect) {
		return noDialect
	}
	for _, need := range c.requires {
		if !slices.Contains(p.Capabilities, need) {
			return noCapability
		}
	}
	if p.unavailable {
		return unknown
	}
	if p.gap(c.ID, dialect) != nil {
		return gapped
	}
	return passes
}

// gap returns the port's gaps.yaml entry for the case on the dialect, or nil.
func (p port) gap(id, dialect string) *gap {
	for i, g := range p.gaps {
		if g.ID == id && (len(g.Dialects) == 0 || slices.Contains(g.Dialects, dialect)) {
			return &p.gaps[i]
		}
	}
	return nil
}

// missingCapabilities lists what the port lacks for the case, or nil.
func (p port) missingCapabilities(c suiteCase) []string {
	var missing []string
	for _, need := range c.requires {
		if !slices.Contains(p.Capabilities, need) && !slices.Contains(missing, need) {
			missing = append(missing, need)
		}
	}
	return missing
}

// tally counts one implementation's units by status.
type tally struct{ pass, gap, noCap, noDialect, unknown int }

func (t *tally) add(s status) {
	switch s {
	case passes:
		t.pass++
	case gapped:
		t.gap++
	case noCapability:
		t.noCap++
	case noDialect:
		t.noDialect++
	case unknown:
		t.unknown++
	}
}

func (t tally) units() int { return t.pass + t.gap + t.noCap + t.noDialect + t.unknown }

// parityCell is what one implementation does with a case that does not pass
// everywhere: the capabilities it lacks, or else the dialects with a gap.
type parityCell struct {
	missing []string
	gaps    []string
}

type parityRow struct {
	c     suiteCase
	cells []parityCell // one per port
}

type parityGroup struct {
	name string
	rows []parityRow
}

type sharedGap struct {
	id       string
	dialects []string
}

type unmatchedGap struct {
	port, id string
}

// parityReport is everything PARITY.md and the website's parity page show.
// Both are rendered from it, so they cannot disagree.
type parityReport struct {
	ports        []port
	cases        []suiteCase
	totals       []tally             // per port
	perDialect   []map[string]*tally // per port, per dialect
	dialectUnits map[string]int      // units the suite asserts per dialect
	unitCount    int
	groups       []parityGroup  // cases that do not pass everywhere
	shared       []sharedGap    // gaps every implementation has
	unmatched    []unmatchedGap // gaps.yaml entries that match no case
}

func analyseParity(ports []port, cases []suiteCase) parityReport {
	r := parityReport{
		ports:        ports,
		cases:        cases,
		totals:       make([]tally, len(ports)),
		perDialect:   make([]map[string]*tally, len(ports)),
		dialectUnits: map[string]int{},
	}
	for i, p := range ports {
		r.perDialect[i] = map[string]*tally{}
		for _, d := range dialects {
			r.perDialect[i][d] = &tally{}
		}
		for _, c := range cases {
			for _, d := range dialects {
				s := p.status(c, d)
				r.perDialect[i][d].add(s)
				r.totals[i].add(s)
			}
		}
	}
	for _, c := range cases {
		for _, d := range dialects {
			if c.asserted(d) {
				r.unitCount++
				r.dialectUnits[d]++
			}
		}
	}

	byGroup := map[string][]suiteCase{}
	var groups []string
	for _, c := range cases {
		if _, ok := byGroup[c.group]; !ok {
			groups = append(groups, c.group)
		}
		byGroup[c.group] = append(byGroup[c.group], c)
	}
	for _, group := range groups {
		g := parityGroup{name: group}
		for _, c := range byGroup[group] {
			cells := make([]parityCell, len(ports))
			any := false
			// common holds the dialects on which every implementation so
			// far has a gap; nil means none has been looked at yet.
			var common []string
			everyone := true
			for i, p := range ports {
				if missing := p.missingCapabilities(c); len(missing) > 0 {
					cells[i].missing = missing
					any = true
					everyone = false
					continue
				}
				var ds []string
				for _, d := range dialects {
					if p.status(c, d) == gapped {
						ds = append(ds, d)
					}
				}
				if len(ds) == 0 {
					everyone = false
					continue
				}
				any = true
				cells[i].gaps = ds
				if common == nil {
					common = ds
				} else {
					common = slices.DeleteFunc(slices.Clone(common), func(d string) bool { return !slices.Contains(ds, d) })
				}
				if len(common) == 0 {
					everyone = false
				}
			}
			if !any {
				continue
			}
			if everyone && len(common) > 0 {
				r.shared = append(r.shared, sharedGap{id: c.ID, dialects: common})
			}
			g.rows = append(g.rows, parityRow{c: c, cells: cells})
		}
		if len(g.rows) > 0 {
			r.groups = append(r.groups, g)
		}
	}

	known := map[string]bool{}
	for _, c := range cases {
		known[c.ID] = true
	}
	for _, p := range ports {
		for _, g := range p.gaps {
			if !known[g.ID] {
				r.unmatched = append(r.unmatched, unmatchedGap{port: p.Name, id: g.ID})
			}
		}
	}
	sort.Slice(r.unmatched, func(i, j int) bool {
		key := func(u unmatchedGap) string { return u.port + " lists `" + u.id + "`" }
		return key(r.unmatched[i]) < key(r.unmatched[j])
	})
	return r
}

// versionLabel is how a port's pinned suite version is shown: "current" when
// it is suiteVersion, a short hash when it is a commit, else the tag.
func versionLabel(version, suiteVersion string) (label string, isHash bool) {
	switch {
	case version == suiteVersion && suiteVersion != "":
		return "current", false
	case len(version) == 40:
		return version[:7], true
	}
	return version, false
}

// parity returns the contents of PARITY.md.
func parity(root string, fetch fetcher, suiteVersion string) (string, error) {
	ports, err := loadPorts(root, fetch)
	if err != nil {
		return "", err
	}
	cases, err := loadSuite(root)
	if err != nil {
		return "", err
	}
	return parityMarkdown(analyseParity(ports, cases), suiteVersion), nil
}

func parityMarkdown(r parityReport, suiteVersion string) string {
	ports := r.ports
	var b strings.Builder
	b.WriteString("# Parity\n\n")
	b.WriteString("<!-- Generated by `conformance parity`. Do not edit. -->\n\n")
	b.WriteString("What each implementation of cel2sql does with each case in this suite, read from the `conformance/gaps.yaml` on the main branch of its repository.\n\n")
	b.WriteString("A **unit** is one case on one dialect. For each implementation a unit is one of:\n\n")
	b.WriteString("- **pass**: the implementation produces the expected SQL, and the SQL selects the expected rows.\n")
	b.WriteString("- **gap**: it is known not to, and says why in its `gaps.yaml`.\n")
	b.WriteString("- **no capability**: the case needs something the implementation's CEL library cannot express. See [Capabilities](SPEC.md#capabilities).\n")
	b.WriteString("- **no dialect**: the implementation does not target that dialect.\n\n")
	b.WriteString("An implementation's own test run fails on any failure that is not listed as a gap, and on any gap that has started to pass, so these numbers cannot drift from what the code does.\n\n")

	// --- summary -----------------------------------------------------------
	b.WriteString("## Summary\n\n")
	b.WriteString("| Implementation | Suite version | Pass | Gap | No capability | No dialect | Passing |\n")
	b.WriteString("|---|---|---:|---:|---:|---:|---:|\n")
	for i, p := range ports {
		t := r.totals[i]
		version, isHash := versionLabel(p.version, suiteVersion)
		if isHash {
			version = "`" + version + "`"
		}
		fmt.Fprintf(&b, "| [%s](https://github.com/%s) | %s | %d | %d | %d | %d | %d%% |\n",
			p.Name, p.Repo, version, t.pass, t.gap, t.noCap, t.noDialect, percent(t.pass, t.units()))
	}
	fmt.Fprintf(&b, "\nThe suite has %d cases and %d units. \"Passing\" is the share of all units, so an implementation without a dialect or a capability is not credited for it.\n\n", len(r.cases), r.unitCount)

	// --- per dialect ---------------------------------------------------------
	b.WriteString("## By dialect\n\n")
	b.WriteString("Units that pass, out of the units the suite asserts on that dialect. A dash means the implementation does not target the dialect.\n\n")
	b.WriteString("| Dialect | Units |")
	for _, p := range ports {
		b.WriteString(" " + p.Name + " |")
	}
	b.WriteString("\n|---|---:|" + strings.Repeat("---:|", len(ports)) + "\n")
	for _, d := range dialects {
		fmt.Fprintf(&b, "| %s | %d |", d, r.dialectUnits[d])
		for i, p := range ports {
			if !slices.Contains(p.Dialects, d) {
				b.WriteString(" - |")
				continue
			}
			fmt.Fprintf(&b, " %d |", r.perDialect[i][d].pass)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")

	// --- cases that do not pass everywhere -----------------------------------
	b.WriteString("## Cases that do not pass everywhere\n\n")
	b.WriteString("Each cell lists the dialects on which the implementation has a gap, or the capability it lacks. An empty cell means every unit of the case passes there. Dialects an implementation does not target are left out.\n\n")
	for _, g := range r.groups {
		fmt.Fprintf(&b, "### %s\n\n| Case |", g.name)
		for _, p := range ports {
			b.WriteString(" " + p.Name + " |")
		}
		b.WriteString("\n|---|" + strings.Repeat("---|", len(ports)) + "\n")
		for _, row := range g.rows {
			cells := make([]string, len(row.cells))
			for i, cell := range row.cells {
				switch {
				case len(cell.missing) > 0:
					cells[i] = "no " + strings.Join(cell.missing, ", ")
				default:
					cells[i] = strings.Join(cell.gaps, ", ")
				}
			}
			fmt.Fprintf(&b, "| `%s` | %s |\n", row.c.ID, strings.Join(cells, " | "))
		}
		b.WriteString("\n")
	}

	// --- shared gaps -----------------------------------------------------------
	b.WriteString("## Gaps every implementation has\n\n")
	if len(r.shared) == 0 {
		b.WriteString("None.\n\n")
	} else {
		b.WriteString("Cases where all of them have a gap on the same dialect. These are the defects that were copied from one implementation to the next.\n\n")
		for _, s := range r.shared {
			fmt.Fprintf(&b, "- `%s` on %s\n", s.id, strings.Join(s.dialects, ", "))
		}
		b.WriteString("\n")
	}

	// --- where the reasons are -----------------------------------------------
	b.WriteString("## Why each gap exists\n\n")
	b.WriteString("Each implementation's `gaps.yaml` gives the SQL it produced or the error the database returned:\n\n")
	for _, p := range ports {
		fmt.Fprintf(&b, "- [%s](%s): %d cases\n", p.Name, p.gapsURL(0), len(p.gaps))
	}

	// --- problems ----------------------------------------------------------------
	if len(r.unmatched) > 0 {
		b.WriteString("\n## Entries that match nothing\n\n")
		b.WriteString("These usually mean an implementation is pinned to an older or newer version of the suite.\n\n")
		for _, u := range r.unmatched {
			fmt.Fprintf(&b, "- %s lists `%s`, which is not a case in this version of the suite.\n", u.port, u.id)
		}
	}
	return b.String()
}

// gapsURL links to the port's gaps.yaml on GitHub, at a line when line > 0.
func (p port) gapsURL(line int) string {
	url := fmt.Sprintf("https://github.com/%s/blob/%s/conformance/gaps.yaml", p.Repo, p.Branch)
	if line > 0 {
		url += fmt.Sprintf("#L%d", line)
	}
	return url
}

func percent(part, whole int) int {
	if whole == 0 {
		return 0
	}
	return (part*100 + whole/2) / whole
}

func writeParity(root, suiteVersion string) error {
	out, err := parity(root, fetchGitHub, suiteVersion)
	if err != nil {
		return err
	}
	path := filepath.Join(root, "PARITY.md")
	if old, err := os.ReadFile(path); err == nil && string(old) == out {
		fmt.Println("PARITY.md is up to date")
		return nil
	}
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		return err
	}
	fmt.Println("wrote", path)
	return nil
}
