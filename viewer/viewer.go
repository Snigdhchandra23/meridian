// Package viewer serves Meridian's graph viewer and editor: a single-page web
// app plus a small JSON API. It is a local developer tool.
//
// The API validates and evaluates documents with the real engine, so what the
// page shows is what production would do. Documents travel in each request
// (unsaved edits can be validated and evaluated), and nothing is kept in
// server memory between requests.
//
// Safety: the handler refuses requests whose Host is not loopback (against DNS
// rebinding) unless Config.AllowAnyHost is set, requires a custom header on
// every write (a cross-site form cannot send one), caps request bodies, and
// the page builds all document text with textContent, never innerHTML.
package viewer

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/akhiljns/meridian/analysis"
	"github.com/akhiljns/meridian/engine"
	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/store"
)

//go:embed web
var webFS embed.FS

const (
	maxBody     = 4 << 20
	evalTimeout = 5 * time.Second
	headerName  = "X-Meridian"
)

// Config describes what the viewer can see and do.
type Config struct {
	// Initial is the document shown on load. Required.
	Initial *graph.Document
	// Store is where "Save version" writes and where versions are listed
	// from. Optional; without it saving is disabled.
	Store store.Store
	// FilePath, if set, lets the page write the document back to that file
	// (the Git workflow: edit in the page, commit the file).
	FilePath string
	// WeightSets are offered in the page for comparing rankings.
	WeightSets []*graph.WeightSet
	// ReadOnly turns the page into a viewer: no save, no write.
	ReadOnly bool
	// AllowAnyHost skips the loopback Host check. Only set it when you have
	// put your own access control in front.
	AllowAnyHost bool
}

type server struct {
	cfg Config
	ws  map[string]*graph.WeightSet
	mux *http.ServeMux
}

// New returns the viewer handler.
func New(cfg Config) (http.Handler, error) {
	if cfg.Initial == nil {
		return nil, errors.New("viewer: Initial document is required")
	}
	s := &server{cfg: cfg, ws: map[string]*graph.WeightSet{}, mux: http.NewServeMux()}
	for _, w := range cfg.WeightSets {
		if err := w.Validate(); err != nil {
			return nil, fmt.Errorf("viewer: weight set %q: %w", w.Name, err)
		}
		s.ws[wsKey(w)] = w
	}
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		return nil, err
	}
	s.mux.Handle("/", http.FileServer(http.FS(sub)))
	s.mux.HandleFunc("GET /api/state", s.state)
	s.mux.HandleFunc("GET /api/document", s.document)
	s.mux.HandleFunc("POST /api/validate", s.validate)
	s.mux.HandleFunc("POST /api/eval", s.eval)
	s.mux.HandleFunc("POST /api/diff", s.diff)
	s.mux.HandleFunc("POST /api/save", s.save)
	s.mux.HandleFunc("POST /api/write-file", s.writeFile)
	return s.guard(s.mux), nil
}

func wsKey(w *graph.WeightSet) string { return w.Name + "@" + w.Version }

// guard applies the host check, the write header check, the body cap and
// response headers.
func (s *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.cfg.AllowAnyHost && !loopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get(headerName) != "1" {
				writeJSON(w, http.StatusForbidden, errBody("missing "+headerName+" header"))
				return
			}
			if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				writeJSON(w, http.StatusUnsupportedMediaType, errBody("content type must be application/json"))
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		next.ServeHTTP(w, r)
	})
}

func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func errBody(msgs ...string) map[string]any { return map[string]any{"errors": msgs} }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// decodeDoc parses a document without validating it, so the page can show
// every problem in a half-edited graph. Unknown fields are an error.
func decodeDoc(raw json.RawMessage) (*graph.Document, error) {
	if len(raw) == 0 {
		return nil, errors.New("document is required")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var d graph.Document
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("document: %w", err)
	}
	return &d, nil
}

// flatten expands joined errors into one message per leaf.
func flatten(err error) []string {
	if err == nil {
		return nil
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		var out []string
		for _, e := range j.Unwrap() {
			out = append(out, flatten(e)...)
		}
		return out
	}
	return []string{err.Error()}
}

// check validates and compiles a document and returns every problem.
func check(d *graph.Document) (*engine.Engine, []string) {
	if errs := flatten(d.Validate()); len(errs) > 0 {
		return nil, errs
	}
	eng, err := engine.Compile(d)
	if err != nil {
		return nil, flatten(err)
	}
	return eng, nil
}

func (s *server) canSave() bool  { return s.cfg.Store != nil && !s.cfg.ReadOnly }
func (s *server) canWrite() bool { return s.cfg.FilePath != "" && !s.cfg.ReadOnly }

type weightSetInfo struct {
	Key     string   `json:"key"`
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Nodes   []string `json:"nodes"`
}

func (s *server) weightSetInfos() []weightSetInfo {
	out := make([]weightSetInfo, 0, len(s.ws))
	for k, w := range s.ws {
		out = append(out, weightSetInfo{Key: k, Name: w.Name, Version: w.Version, Nodes: w.Nodes()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (s *server) state(w http.ResponseWriter, r *http.Request) {
	d := s.cfg.Initial
	digest, _ := d.Digest()
	resp := map[string]any{
		"document":    d,
		"digest":      digest,
		"read_only":   s.cfg.ReadOnly,
		"can_save":    s.canSave(),
		"can_write":   s.canWrite(),
		"weight_sets": s.weightSetInfos(),
		"versions":    []store.VersionInfo{},
		"file_path":   "",
	}
	if s.canWrite() {
		resp["file_path"] = filepath.Base(s.cfg.FilePath)
	}
	if l, ok := s.cfg.Store.(store.Lister); ok {
		if vs, err := l.Versions(r.Context(), d.Name); err == nil {
			resp["versions"] = vs
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// document returns one stored version, for the version picker.
func (s *server) document(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Store == nil {
		writeJSON(w, http.StatusNotFound, errBody("no store configured"))
		return
	}
	name, ref := r.URL.Query().Get("name"), r.URL.Query().Get("ref")
	d, err := s.cfg.Store.Get(r.Context(), name, ref)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, errBody("version not found"))
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errBody(err.Error()))
		return
	}
	digest, _ := d.Digest()
	writeJSON(w, http.StatusOK, map[string]any{"document": d, "digest": digest})
}

type docReq struct {
	Document json.RawMessage `json:"document"`
}

func readDoc(w http.ResponseWriter, r *http.Request, into any, raw func() json.RawMessage) (*graph.Document, bool) {
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("request: "+err.Error()))
		return nil, false
	}
	d, err := decodeDoc(raw())
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, errBody(err.Error()))
		return nil, false
	}
	return d, true
}

func (s *server) validate(w http.ResponseWriter, r *http.Request) {
	var req docReq
	d, ok := readDoc(w, r, &req, func() json.RawMessage { return req.Document })
	if !ok {
		return
	}
	_, errs := check(d)
	resp := map[string]any{"ok": len(errs) == 0, "errors": nonNil(errs), "warnings": []string{}}
	if len(errs) == 0 {
		digest, _ := d.Digest()
		resp["digest"] = digest
		var warns []string
		if c := analysis.CycleNodes(d); len(c) > 0 {
			warns = append(warns, "cycle through next edges: "+strings.Join(c, ", ")+" (allowed; each node is walked once per path)")
		}
		if u := analysis.Unreachable(d); len(u) > 0 {
			warns = append(warns, "unreachable from any root: "+strings.Join(u, ", "))
		}
		resp["warnings"] = nonNil(warns)
	}
	writeJSON(w, http.StatusOK, resp)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

type evalReq struct {
	Document  json.RawMessage `json:"document"`
	Facts     map[string]any  `json:"facts"`
	WeightSet string          `json:"weight_set"`
}

func (s *server) eval(w http.ResponseWriter, r *http.Request) {
	var req evalReq
	d, ok := readDoc(w, r, &req, func() json.RawMessage { return req.Document })
	if !ok {
		return
	}
	eng, errs := check(d)
	if len(errs) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, errBody(errs...))
		return
	}
	if req.WeightSet != "" {
		ws, found := s.ws[req.WeightSet]
		if !found {
			writeJSON(w, http.StatusUnprocessableEntity, errBody("unknown weight set "+req.WeightSet))
			return
		}
		if ws.Graph != d.Name {
			writeJSON(w, http.StatusUnprocessableEntity, errBody(fmt.Sprintf("weight set %s is for graph %q, not %q", req.WeightSet, ws.Graph, d.Name)))
			return
		}
		var err error
		if eng, err = eng.WithWeightSet(ws); err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, errBody(flatten(err)...))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), evalTimeout)
	defer cancel()
	res, err := eng.Evaluate(ctx, req.Facts)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, errBody(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type diffReq struct {
	Base     json.RawMessage `json:"base"`
	Document json.RawMessage `json:"document"`
}

func (s *server) diff(w http.ResponseWriter, r *http.Request) {
	var req diffReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("request: "+err.Error()))
		return
	}
	base, err := decodeDoc(req.Base)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, errBody("base: "+err.Error()))
		return
	}
	cur, err := decodeDoc(req.Document)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, errBody(err.Error()))
		return
	}
	for _, d := range []*graph.Document{base, cur} {
		if errs := flatten(d.Validate()); len(errs) > 0 {
			writeJSON(w, http.StatusUnprocessableEntity, errBody(errs...))
			return
		}
	}
	diff, err := analysis.Compare(base, cur)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, errBody(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"diff": diff, "empty": diff.Empty()})
}

// save writes a new immutable version to the store. Only a document that
// compiles may be saved.
func (s *server) save(w http.ResponseWriter, r *http.Request) {
	if !s.canSave() {
		writeJSON(w, http.StatusForbidden, errBody("saving is disabled"))
		return
	}
	var req docReq
	d, ok := readDoc(w, r, &req, func() json.RawMessage { return req.Document })
	if !ok {
		return
	}
	if _, errs := check(d); len(errs) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, errBody(errs...))
		return
	}
	digest, err := s.cfg.Store.Put(r.Context(), d)
	switch {
	case errors.Is(err, store.ErrImmutable):
		writeJSON(w, http.StatusConflict, errBody(fmt.Sprintf("version %q of %q already exists with different content; choose a new version", d.Version, d.Name)))
	case err != nil:
		writeJSON(w, http.StatusUnprocessableEntity, errBody(err.Error()))
	default:
		writeJSON(w, http.StatusOK, map[string]any{"digest": digest, "version": d.Version})
	}
}

// writeFile replaces the file the viewer was started with, atomically, with
// the canonical form of the document.
func (s *server) writeFile(w http.ResponseWriter, r *http.Request) {
	if !s.canWrite() {
		writeJSON(w, http.StatusForbidden, errBody("writing the file is disabled"))
		return
	}
	var req docReq
	d, ok := readDoc(w, r, &req, func() json.RawMessage { return req.Document })
	if !ok {
		return
	}
	if _, errs := check(d); len(errs) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, errBody(errs...))
		return
	}
	canon, err := d.Canonical()
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, errBody(err.Error()))
		return
	}
	b, err := json.MarshalIndent(canon, "", "  ")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errBody(err.Error()))
		return
	}
	if err := atomicWrite(s.cfg.FilePath, append(b, '\n')); err != nil {
		writeJSON(w, http.StatusInternalServerError, errBody(err.Error()))
		return
	}
	digest, _ := d.Digest()
	writeJSON(w, http.StatusOK, map[string]any{"digest": digest, "file": filepath.Base(s.cfg.FilePath)})
}

func atomicWrite(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".meridian-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := io.Copy(tmp, bytes.NewReader(data)); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if fi, err := os.Stat(path); err == nil {
		_ = os.Chmod(tmp.Name(), fi.Mode().Perm())
	} else {
		_ = os.Chmod(tmp.Name(), 0o644)
	}
	return os.Rename(tmp.Name(), path)
}
