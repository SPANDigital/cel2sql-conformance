package main

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// OpenSearch has no tables or SQL DDL. Each dataset is an index of the same
// name, created from fixtures/opensearch/<dataset>.json (settings and
// mappings) and filled from fixtures/opensearch/<dataset>.ndjson (a _bulk
// request body, one document per row, with the row id as the document id).
//
// The mapping is what the expected OpenSearch SQL assumes:
//
//   - A string is a keyword, so = and LIKE compare the whole value exactly.
//   - An int is a long, a double a double, a bool a boolean, and bytes are
//     binary (base64 in the document).
//   - A timestamp is a date in the default format; a date, time or datetime
//     is a date whose only format is strict_date, strict_hour_minute_second
//     or strict_date_hour_minute_second, which the SQL plugin reads as DATE,
//     TIME and TIMESTAMP.
//   - A list of scalars is a multi-valued field of the element type.
//   - A map or JSON column is an object whose properties are every key any
//     row has, so that its keys are addressed by dot path (page.title). A
//     JSON array of objects anywhere in it is a nested field, which the SQL
//     plugin queries with nested(path.field, path).
//     A JSON number is a double, as it is in CEL; a map<string,int> value is
//     a long, and a map<string,uint> value an unsigned_long.
//   - A list of lists is a flattened multi-valued keyword, and a
//     session_timestamp a date.
//
// The mapping is strict, so a document with a field the generator did not
// map is rejected rather than mapped dynamically.
//
// A row of datasets.yaml may carry the key `opensearch`, a map from JSON
// columns to the values OpenSearch's document holds in their place, both for
// the mapping and for the document. A key of a JSON column has one type in
// the mapping, and a row whose value cannot take it (a number where other
// rows hold an object) gives OpenSearch another value instead.

// osRowKey is the key of a row of datasets.yaml that holds the values of its
// OpenSearch document that differ from the row's own.
const osRowKey = "opensearch"

// osOverrideProblems checks the osRowKey of every row of datasets: it must be
// a map, and may replace only JSON columns. `validate` reports the problems,
// and `ddl` and generateOpenSearch refuse to write fixtures while there are
// any, so that an override can never change an id or any other column.
func osOverrideProblems(datasets map[string]dataset) []string {
	var problems []string
	for name, d := range datasets {
		_, types := d.columns()
		for i, row := range d.Rows {
			v, ok := row[osRowKey]
			if !ok {
				continue
			}
			where := fmt.Sprintf("fixtures/datasets.yaml: %s row %d (id %v)", name, i+1, row["id"])
			override, isMap := v.(map[string]any)
			if !isMap {
				problems = append(problems, fmt.Sprintf("%s: %s must be a map from columns to values", where, osRowKey))
				continue
			}
			for col := range override {
				if t := types[col]; t != "json" && t != "jsonb" {
					problems = append(problems, fmt.Sprintf("%s: %s replaces %q, which is not a JSON column", where, osRowKey, col))
				}
			}
		}
	}
	sort.Strings(problems)
	return problems
}

// osRowValue returns the value of col in the OpenSearch document of row.
func osRowValue(row map[string]any, col string) any {
	if override, ok := row[osRowKey].(map[string]any); ok {
		if v, ok := override[col]; ok {
			return v
		}
	}
	return row[col]
}

var osScalarTypes = map[string]string{
	"string": "keyword", "int": "long", "double": "double", "bool": "boolean", "bytes": "binary",
	"timestamp": "date", "list<string>": "keyword", "list<int>": "long",
	"list<list<string>>": "keyword", "session_timestamp": "date",
}

var osDateFormats = map[string]string{
	"date":     "strict_date",
	"time":     "strict_hour_minute_second",
	"datetime": "strict_date_hour_minute_second",
}

// osField is one field of an OpenSearch mapping.
type osField struct {
	Type       string              `json:"type,omitempty"`
	Format     string              `json:"format,omitempty"`
	Dynamic    string              `json:"dynamic,omitempty"`
	Properties map[string]*osField `json:"properties,omitempty"`
}

// mergeJSON widens f to hold v, a value of a map or JSON column. number is
// the type a JSON number is mapped to.
func (f *osField) mergeJSON(v any, number string) error {
	set := func(typ string) error {
		if f.Type != "" && f.Type != typ {
			return fmt.Errorf("both %s and %s", f.Type, typ)
		}
		f.Type = typ
		return nil
	}
	switch v := v.(type) {
	case nil:
		return nil
	case string:
		return set("keyword")
	case bool:
		return set("boolean")
	case int, uint64, float64:
		return set(number)
	case map[string]any:
		if f.Type != "nested" {
			if err := set("object"); err != nil {
				return err
			}
		}
		if f.Properties == nil {
			f.Properties = map[string]*osField{}
		}
		for k, item := range v {
			child := f.Properties[k]
			if child == nil {
				child = &osField{}
				f.Properties[k] = child
			}
			if err := child.mergeJSON(item, number); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
		return nil
	case []any:
		for _, item := range v {
			if _, ok := item.(map[string]any); ok {
				if f.Type == "object" {
					return fmt.Errorf("both an object and a list of objects")
				}
				f.Type = "nested"
			}
			if err := f.mergeJSON(item, number); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("unexpected value %v of type %T", v, v)
}

// finish gives every field that no row set a value for a type.
func (f *osField) finish() {
	if f.Type == "" {
		if f.Properties != nil {
			f.Type = "object"
		} else {
			f.Type = "keyword"
		}
	}
	for _, c := range f.Properties {
		c.finish()
	}
}

func osMapping(d dataset) (*osField, error) {
	cols, types := d.columns()
	root := &osField{Dynamic: "strict", Properties: map[string]*osField{}}
	for _, col := range cols {
		typ := types[col]
		if t, ok := osScalarTypes[typ]; ok {
			root.Properties[col] = &osField{Type: t}
			continue
		}
		if format, ok := osDateFormats[typ]; ok {
			root.Properties[col] = &osField{Type: "date", Format: format}
			continue
		}
		number := "double"
		switch typ {
		case "map<string,int>", "map<string,list<int>>":
			number = "long"
		case "map<string,uint>":
			number = "unsigned_long"
		case "map<string,string>", "map<string,list<string>>", "map<string,list<double>>", "json", "jsonb":
		default:
			return nil, fmt.Errorf("column %s: no OpenSearch type for %q", col, typ)
		}
		f := &osField{}
		for _, row := range d.Rows {
			if err := f.mergeJSON(osRowValue(row, col), number); err != nil {
				return nil, fmt.Errorf("column %s, row id %v: %w", col, row["id"], err)
			}
		}
		f.finish()
		root.Properties[col] = f
	}
	return root, nil
}

// osValue converts a value of datasets.yaml to the value in the document.
func osValue(typ string, v any) (any, error) {
	switch typ {
	case "bytes":
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("want bytes as a quoted hexadecimal string, got %T", v)
		}
		b, err := hex.DecodeString(s)
		if err != nil {
			return nil, err
		}
		return base64.StdEncoding.EncodeToString(b), nil
	case "timestamp", "session_timestamp":
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("want an RFC 3339 string, got %T", v)
		}
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return nil, err
		}
		return s, nil
	case "date", "time", "datetime":
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("want a string, got %T", v)
		}
		if _, err := time.Parse(zonelessLayouts[typ][0], s); err != nil {
			return nil, err
		}
		return s, nil
	case "double":
		if n, ok := v.(int); ok {
			return float64(n), nil
		}
	}
	return v, nil
}

const osFixtureDir = "opensearch"

// generateOpenSearch returns the fixture files for OpenSearch, keyed by their
// name under fixtures/opensearch.
func generateOpenSearch(datasets map[string]dataset) (map[string]string, error) {
	if problems := osOverrideProblems(datasets); len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "\n"))
	}
	out := map[string]string{}
	for name, d := range datasets {
		mapping, err := osMapping(d)
		if err != nil {
			return nil, fmt.Errorf("dataset %s: %w", name, err)
		}
		index := map[string]any{
			"settings": map[string]any{"number_of_shards": 1, "number_of_replicas": 0},
			"mappings": mapping,
		}
		data, err := json.MarshalIndent(index, "", "  ")
		if err != nil {
			return nil, err
		}
		out[name+".json"] = string(data) + "\n"

		cols, types := d.columns()
		var b strings.Builder
		for _, row := range d.Rows {
			doc := map[string]any{}
			for _, col := range cols {
				value := osRowValue(row, col)
				if value == nil {
					continue
				}
				v, err := osValue(types[col], value)
				if err != nil {
					return nil, fmt.Errorf("dataset %s, row id %v, column %s: %w", name, row["id"], col, err)
				}
				doc[col] = v
			}
			action, _ := json.Marshal(map[string]any{"index": map[string]any{"_index": name, "_id": fmt.Sprint(row["id"])}})
			line, err := json.Marshal(doc)
			if err != nil {
				return nil, fmt.Errorf("dataset %s, row id %v: %w", name, row["id"], err)
			}
			b.Write(action)
			b.WriteString("\n")
			b.Write(line)
			b.WriteString("\n")
		}
		out[name+".ndjson"] = b.String()
	}
	return out, nil
}

// --- running on OpenSearch -------------------------------------------------------

// osCheck is one query the self-check runs on OpenSearch.
type osCheck struct {
	Label  string `json:"label"`
	Query  string `json:"query"`
	Params []any  `json:"parameters,omitempty"`
}

// osParam converts a value of params.values to an entry of the SQL plugin's
// "parameters" array.
func osParam(v map[string]any) (any, error) {
	for typ, val := range v {
		switch typ {
		case "string":
			return map[string]any{"type": "string", "value": val}, nil
		case "int":
			return map[string]any{"type": "long", "value": val}, nil
		case "double":
			return map[string]any{"type": "double", "value": val}, nil
		case "bool":
			return map[string]any{"type": "boolean", "value": val}, nil
		}
		return nil, fmt.Errorf("no OpenSearch parameter type for %s", typ)
	}
	return nil, fmt.Errorf("empty parameter value")
}

// osRequest posts body to path and returns the response.
func osRequest(client *http.Client, method, url, contentType string, body []byte) (int, []byte, error) {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, data, err
}

// osClusterSettings lifts two limits the self-check would pass. The SQL
// plugin runs any condition it cannot turn into a query as a script, each a
// new one, and the default limit on compilations (75 every 5 minutes) is less
// than the cases need. And it opens a point in time for each query, kept
// alive for a minute (3.5.0), where a node holds at most 300 by default, fewer
// than the checks the self-check runs in a minute.
const osClusterSettings = `{"persistent":{"script.context.filter.max_compilations_rate":"10000/1m","search.max_open_pit_context":10000}}`

// loadOpenSearch recreates each index from the fixture files.
func loadOpenSearch(client *http.Client, root, url string) error {
	if status, body, err := osRequest(client, http.MethodPut, url+"/_cluster/settings", "application/json", []byte(osClusterSettings)); err != nil {
		return err
	} else if status != http.StatusOK {
		return fmt.Errorf("setting the script compilation and point-in-time limits: %d %s", status, body)
	}
	files, err := filepath.Glob(filepath.Join(root, "fixtures", osFixtureDir, "*.json"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, path := range files {
		name := strings.TrimSuffix(filepath.Base(path), ".json")
		index, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		docs, err := os.ReadFile(strings.TrimSuffix(path, ".json") + ".ndjson")
		if err != nil {
			return err
		}
		if status, body, err := osRequest(client, http.MethodDelete, url+"/"+name, "", nil); err != nil {
			return err
		} else if status != http.StatusOK && status != http.StatusNotFound {
			return fmt.Errorf("deleting index %s: %d %s", name, status, body)
		}
		if status, body, err := osRequest(client, http.MethodPut, url+"/"+name, "application/json", index); err != nil {
			return err
		} else if status != http.StatusOK {
			return fmt.Errorf("creating index %s: %d %s", name, status, body)
		}
		status, body, err := osRequest(client, http.MethodPost, url+"/_bulk?refresh=true", "application/x-ndjson", docs)
		if err != nil {
			return err
		}
		var result struct {
			Errors bool `json:"errors"`
		}
		if status != http.StatusOK || json.Unmarshal(body, &result) != nil || result.Errors {
			return fmt.Errorf("loading index %s: %d %s", name, status, body)
		}
	}
	return nil
}

// runOpenSearchSQL runs one query through the SQL plugin, in the jdbc
// format, and returns the first column of every row.
func runOpenSearchSQL(client *http.Client, url string, c osCheck) ([]any, error) {
	payload := map[string]any{"query": c.Query}
	if c.Params != nil {
		payload["parameters"] = c.Params
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	status, data, err := osRequest(client, http.MethodPost, url+"/_plugins/_sql?format=jdbc", "application/json", body)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Datarows [][]any `json:"datarows"`
		Error    *struct {
			Type    string `json:"type"`
			Reason  string `json:"reason"`
			Details string `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("status %d: %s", status, data)
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("%s: %s: %s", resp.Error.Type, resp.Error.Reason, resp.Error.Details)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("status %d: %s", status, data)
	}
	ids := make([]any, len(resp.Datarows))
	for i, row := range resp.Datarows {
		if len(row) == 0 {
			return nil, fmt.Errorf("a row with no columns")
		}
		ids[i] = row[0]
	}
	return ids, nil
}

// onCurrentEngine reports whether the SQL plugin runs c on its current
// engine. A query the current engine cannot plan falls back to the legacy
// engine, which the expected text must not rely on. Asked to explain a query,
// the current engine answers with its plan under "root", and the legacy
// engine with the search request it would send.
func onCurrentEngine(client *http.Client, url string, c osCheck) (bool, error) {
	payload := map[string]any{"query": c.Query}
	if c.Params != nil {
		payload["parameters"] = c.Params
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return false, err
	}
	status, data, err := osRequest(client, http.MethodPost, url+"/_plugins/_sql/_explain", "application/json", body)
	if err != nil {
		return false, err
	}
	var plan map[string]json.RawMessage
	if err := json.Unmarshal(data, &plan); err != nil || status != http.StatusOK {
		return false, fmt.Errorf("explaining: status %d: %s", status, data)
	}
	_, ok := plan["root"]
	return ok, nil
}

// runOpenSearch loads the fixtures into the OpenSearch at url and runs every
// check, printing what `conformance expected opensearch` prints when every
// check passes. A query that fails prints its error in place of the ids, and
// one that runs only on the plugin's legacy engine prints LEGACY ENGINE
// before them.
func runOpenSearch(root, url string, w io.Writer) error {
	url = strings.TrimSuffix(url, "/")
	client := &http.Client{Timeout: 60 * time.Second}
	if err := loadOpenSearch(client, root, url); err != nil {
		return err
	}
	checks, err := openSearchChecks(root)
	if err != nil {
		return err
	}
	for _, c := range checks {
		ids, err := runOpenSearchSQL(client, url, c)
		if err != nil {
			fmt.Fprintf(w, "%s=ERROR %s\n", c.Label, strings.Join(strings.Fields(err.Error()), " "))
			continue
		}
		nums := make([]int, len(ids))
		for i, id := range ids {
			n, ok := id.(float64)
			if !ok {
				return fmt.Errorf("%s: id %v is not a number", c.Label, id)
			}
			nums[i] = int(n)
		}
		slices.Sort(nums)
		current, err := onCurrentEngine(client, url, c)
		if err != nil {
			fmt.Fprintf(w, "%s=ERROR %s\n", c.Label, strings.Join(strings.Fields(err.Error()), " "))
			continue
		}
		if !current {
			fmt.Fprintf(w, "%s=LEGACY ENGINE %s\n", c.Label, joinIDs(nums))
			continue
		}
		fmt.Fprintf(w, "%s=%s\n", c.Label, joinIDs(nums))
	}
	return nil
}

func joinIDs(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprint(id)
	}
	return strings.Join(parts, ",")
}
