package viewer_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/store/file"
	"github.com/akhiljns/meridian/viewer"
)

func creditDoc(t *testing.T) *graph.Document {
	t.Helper()
	f, err := os.Open("../examples/credit/graph.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, err := graph.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func weightSet(t *testing.T) *graph.WeightSet {
	t.Helper()
	f, err := os.Open("../examples/credit/weightset.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ws, err := graph.ParseWeightSet(f)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

type env struct {
	srv  *httptest.Server
	dir  string
	file string
}

func setup(t *testing.T, mutate func(*viewer.Config)) *env {
	t.Helper()
	dir := t.TempDir()
	fpath := filepath.Join(dir, "graph.json")
	b, _ := os.ReadFile("../examples/credit/graph.json")
	if err := os.WriteFile(fpath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := viewer.Config{
		Initial:    creditDoc(t),
		Store:      file.New(filepath.Join(dir, "store")),
		FilePath:   fpath,
		WeightSets: []*graph.WeightSet{weightSet(t)},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	h, err := viewer.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &env{srv: srv, dir: dir, file: fpath}
}

func (e *env) post(t *testing.T, path string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.srv.URL+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Meridian", "1")
	return do(t, req)
}

func (e *env) get(t *testing.T, path string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("GET", e.srv.URL+path, nil)
	return do(t, req)
}

func do(t *testing.T, req *http.Request) (int, map[string]any) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m
}

var facts = map[string]any{"overdue_amount": 5000, "card_utilisation_pct": 80, "enquiries_6m": 4,
	"has_dormant_card": false, "active_loans": 1, "has_pay_in_3": false}

func docJSON(t *testing.T, d *graph.Document) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestServesThePage(t *testing.T) {
	e := setup(t, nil)
	for path, want := range map[string]string{"/": "<title>Meridian</title>", "/app.js": "MeridianLayout", "/layout.js": "function layout", "/style.css": "svg.graph"} {
		resp, err := http.Get(e.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(b), want) {
			t.Errorf("%s: status %d, missing %q", path, resp.StatusCode, want)
		}
		if resp.Header.Get("Content-Security-Policy") == "" || resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: security headers missing", path)
		}
	}
}

func TestState(t *testing.T) {
	e := setup(t, nil)
	code, m := e.get(t, "/api/state")
	if code != 200 || m["can_save"] != true || m["can_write"] != true || m["read_only"] != false {
		t.Fatalf("state = %d %v", code, m)
	}
	if m["file_path"] != "graph.json" {
		t.Errorf("file_path must be the base name only, got %v", m["file_path"])
	}
	if ws := m["weight_sets"].([]any); len(ws) != 1 || ws[0].(map[string]any)["key"] != "enquiry-focus@1" {
		t.Errorf("weight_sets = %v", ws)
	}
}

func TestValidate(t *testing.T) {
	e := setup(t, nil)
	_, ok := e.post(t, "/api/validate", map[string]any{"document": creditDoc(t)})
	if ok["ok"] != true || !strings.HasPrefix(ok["digest"].(string), "sha256:") {
		t.Errorf("good doc: %v", ok)
	}

	bad := creditDoc(t)
	bad.Nodes[0].AppliesWhen = "overdue_amount >"
	bad.Nodes[1].Weights = map[string]graph.Weight{"impact": "card_utilisation_pct > 1.0"}
	_, resp := e.post(t, "/api/validate", map[string]any{"document": bad})
	if resp["ok"] != false {
		t.Fatalf("bad doc accepted: %v", resp)
	}
	errs := resp["errors"].([]any)
	joined := ""
	for _, x := range errs {
		joined += x.(string) + "\n"
	}
	if len(errs) < 2 || !strings.Contains(joined, "applies_when") || !strings.Contains(joined, "weight") {
		t.Errorf("want one message per problem, got %d:\n%s", len(errs), joined)
	}

	// Unknown fields are reported, not ignored.
	code, resp := e.post(t, "/api/validate", map[string]any{"document": map[string]any{"name": "g", "version": "1", "nodes": []any{}, "wieghts": 1}})
	if code != 422 || !strings.Contains(resp["errors"].([]any)[0].(string), "wieghts") {
		t.Errorf("unknown field: %d %v", code, resp)
	}
}

func TestValidateWarnsAboutCyclesAndUnreachable(t *testing.T) {
	e := setup(t, nil)
	d := &graph.Document{Name: "g", Version: "1", Nodes: []graph.Node{{ID: "a", Entry: true}, {ID: "f"}, {ID: "g"}},
		Edges: []graph.Edge{{From: "f", To: "g", Type: graph.EdgeNext}, {From: "g", To: "f", Type: graph.EdgeNext}}}
	_, resp := e.post(t, "/api/validate", map[string]any{"document": d})
	w := resp["warnings"].([]any)
	if resp["ok"] != true || len(w) != 2 {
		t.Fatalf("warnings = %v (ok=%v)", w, resp["ok"])
	}
}

func TestEvalMatchesTheEngineAndHonoursWeightSets(t *testing.T) {
	e := setup(t, nil)
	code, r := e.post(t, "/api/eval", map[string]any{"document": creditDoc(t), "facts": facts})
	if code != 200 {
		t.Fatalf("eval = %d %v", code, r)
	}
	next := r["next"].([]any)
	if next[0].(map[string]any)["id"] != "clear_overdue" {
		t.Errorf("first = %v", next[0])
	}
	_, r = e.post(t, "/api/eval", map[string]any{"document": creditDoc(t), "facts": facts, "weight_set": "enquiry-focus@1"})
	if r["next"].([]any)[0].(map[string]any)["id"] != "no_new_enquiries" || r["weight_set"] == nil {
		t.Errorf("weight set not applied: %v", r["next"])
	}
	if code, _ := e.post(t, "/api/eval", map[string]any{"document": creditDoc(t), "facts": facts, "weight_set": "nope@1"}); code != 422 {
		t.Errorf("unknown weight set = %d", code)
	}
}

func TestEvalUsesTheEditedDocumentNotAServerCopy(t *testing.T) {
	e := setup(t, nil)
	d := creditDoc(t)
	for i := range d.Nodes {
		if d.Nodes[i].ID == "pay_on_time" {
			d.Nodes[i].Weights = map[string]graph.Weight{"impact": "1000", "effort": "1"}
		}
	}
	_, r := e.post(t, "/api/eval", map[string]any{"document": d, "facts": facts})
	if r["next"].([]any)[0].(map[string]any)["id"] != "pay_on_time" {
		t.Errorf("unsaved edit ignored: %v", r["next"])
	}
}

func TestEvalRejectsBadInput(t *testing.T) {
	e := setup(t, nil)
	bad := creditDoc(t)
	bad.Nodes[0].AppliesWhen = "nope +"
	if code, _ := e.post(t, "/api/eval", map[string]any{"document": bad, "facts": facts}); code != 422 {
		t.Errorf("invalid doc = %d, want 422", code)
	}
	code, r := e.post(t, "/api/eval", map[string]any{"document": creditDoc(t), "facts": map[string]any{"active_loans": "many"}})
	if code != 422 || !strings.Contains(r["errors"].([]any)[0].(string), "active_loans") {
		t.Errorf("wrong fact type = %d %v", code, r)
	}
}

func TestDiff(t *testing.T) {
	e := setup(t, nil)
	base, cur := creditDoc(t), creditDoc(t)
	cur.Nodes = cur.Nodes[:len(cur.Nodes)-1]
	cur.Edges = cur.Edges[:0]
	cur.Scorer = "impact"
	_, r := e.post(t, "/api/diff", map[string]any{"base": docJSON(t, base), "document": docJSON(t, cur)})
	d := r["diff"].(map[string]any)
	if len(d["nodes_removed"].([]any)) != 1 || len(d["edges_removed"].([]any)) != 6 || d["meta"].([]any)[0] != "scorer" || r["empty"] != false {
		t.Errorf("diff = %v", r)
	}
	_, r = e.post(t, "/api/diff", map[string]any{"base": docJSON(t, base), "document": docJSON(t, base)})
	if r["empty"] != true {
		t.Errorf("identical docs: %v", r)
	}
}

func TestSaveCreatesImmutableVersions(t *testing.T) {
	e := setup(t, nil)
	d := creditDoc(t)
	d.Version = "3"
	code, r := e.post(t, "/api/save", map[string]any{"document": d})
	if code != 200 || !strings.HasPrefix(r["digest"].(string), "sha256:") {
		t.Fatalf("save = %d %v", code, r)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "store", d.Name, "3.json")); err != nil {
		t.Errorf("file not written: %v", err)
	}
	if code, _ := e.post(t, "/api/save", map[string]any{"document": d}); code != 200 {
		t.Errorf("saving identical content again = %d, want 200", code)
	}
	d.Nodes[0].Weights = map[string]graph.Weight{"impact": "1", "effort": "1"}
	if code, r := e.post(t, "/api/save", map[string]any{"document": d}); code != 409 || !strings.Contains(r["errors"].([]any)[0].(string), "already exists") {
		t.Errorf("changed content under the same version = %d %v", code, r)
	}
	// It shows up in state and can be opened.
	_, st := e.get(t, "/api/state")
	if len(st["versions"].([]any)) != 1 {
		t.Errorf("versions = %v", st["versions"])
	}
	code, got := e.get(t, "/api/document?name="+d.Name+"&ref=3")
	if code != 200 || got["document"].(map[string]any)["version"] != "3" {
		t.Errorf("open version = %d %v", code, got)
	}
	if code, _ := e.get(t, "/api/document?name="+d.Name+"&ref=99"); code != 404 {
		t.Errorf("missing version = %d", code)
	}
}

func TestSaveRefusesAnUncompilableGraph(t *testing.T) {
	e := setup(t, nil)
	d := creditDoc(t)
	d.Version = "9"
	d.Nodes[0].AppliesWhen = "broken >"
	if code, _ := e.post(t, "/api/save", map[string]any{"document": d}); code != 422 {
		t.Errorf("save of invalid graph = %d, want 422", code)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "store", d.Name, "9.json")); err == nil {
		t.Error("an invalid graph must not be written")
	}
}

func TestWriteFile(t *testing.T) {
	e := setup(t, nil)
	d := creditDoc(t)
	d.Description = "edited in the viewer"
	code, r := e.post(t, "/api/write-file", map[string]any{"document": d})
	if code != 200 || r["file"] != "graph.json" {
		t.Fatalf("write = %d %v", code, r)
	}
	f, err := os.Open(e.file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	back, err := graph.Parse(f)
	if err != nil || back.Description != "edited in the viewer" {
		t.Fatalf("file content: %v %+v", err, back)
	}
	want, _ := d.Digest()
	if got, _ := back.Digest(); got != want {
		t.Error("the written file must hash to the document's digest")
	}
	if entries, _ := os.ReadDir(filepath.Dir(e.file)); len(entries) != 1 || entries[0].Name() != "graph.json" { // the store dir only appears on first save
		var names []string
		for _, en := range entries {
			names = append(names, en.Name())
		}
		t.Errorf("temp files left behind: %v", names)
	}
}

func TestReadOnlyDisablesWrites(t *testing.T) {
	e := setup(t, func(c *viewer.Config) { c.ReadOnly = true })
	_, st := e.get(t, "/api/state")
	if st["can_save"] != false || st["can_write"] != false || st["read_only"] != true {
		t.Errorf("state = %v", st)
	}
	for _, p := range []string{"/api/save", "/api/write-file"} {
		if code, _ := e.post(t, p, map[string]any{"document": creditDoc(t)}); code != 403 {
			t.Errorf("%s = %d, want 403", p, code)
		}
	}
	if code, _ := e.post(t, "/api/eval", map[string]any{"document": creditDoc(t), "facts": facts}); code != 200 {
		t.Errorf("evaluation must still work read-only, got %d", code)
	}
}

func TestWithoutAStoreOrFile(t *testing.T) {
	e := setup(t, func(c *viewer.Config) { c.Store = nil; c.FilePath = "" })
	_, st := e.get(t, "/api/state")
	if st["can_save"] != false || st["can_write"] != false {
		t.Errorf("state = %v", st)
	}
	if code, _ := e.post(t, "/api/save", map[string]any{"document": creditDoc(t)}); code != 403 {
		t.Errorf("save without a store = %d", code)
	}
}

func TestBrowserSafetyGuards(t *testing.T) {
	e := setup(t, nil)
	body, _ := json.Marshal(map[string]any{"document": creditDoc(t)})

	// A cross-site form post cannot set the custom header.
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/save", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if code, _ := do(t, req); code != 403 {
		t.Errorf("missing header = %d, want 403", code)
	}
	// Form content types are refused even with the header.
	req, _ = http.NewRequest("POST", e.srv.URL+"/api/validate", bytes.NewReader(body))
	req.Header.Set("X-Meridian", "1")
	req.Header.Set("Content-Type", "text/plain")
	if code, _ := do(t, req); code != 415 {
		t.Errorf("text/plain = %d, want 415", code)
	}
	// A rebinding attack arrives with a foreign Host header.
	h, _ := viewer.New(viewer.Config{Initial: creditDoc(t)})
	for _, host := range []string{"evil.example", "evil.example:8787", "127.0.0.1.evil.example"} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/state", nil)
		r.Host = host
		h.ServeHTTP(rec, r)
		if rec.Code != 403 {
			t.Errorf("Host %q = %d, want 403", host, rec.Code)
		}
	}
	for _, host := range []string{"localhost:8787", "127.0.0.1:8787", "[::1]:8787", "localhost"} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/state", nil)
		r.Host = host
		h.ServeHTTP(rec, r)
		if rec.Code != 200 {
			t.Errorf("Host %q = %d, want 200", host, rec.Code)
		}
	}
	// Bodies are capped.
	big := bytes.Repeat([]byte("a"), 5<<20)
	req, _ = http.NewRequest("POST", e.srv.URL+"/api/validate", bytes.NewReader(append([]byte(`{"document":"`), big...)))
	req.Header.Set("X-Meridian", "1")
	req.Header.Set("Content-Type", "application/json")
	if code, _ := do(t, req); code == 200 {
		t.Error("an oversized body must be rejected")
	}
}

func TestAllowAnyHost(t *testing.T) {
	h, _ := viewer.New(viewer.Config{Initial: creditDoc(t), AllowAnyHost: true})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/state", nil)
	r.Host = "graphs.internal"
	h.ServeHTTP(rec, r)
	if rec.Code != 200 {
		t.Errorf("AllowAnyHost = %d", rec.Code)
	}
}

func TestNewRequiresADocument(t *testing.T) {
	if _, err := viewer.New(viewer.Config{}); err == nil {
		t.Error("want error")
	}
}
