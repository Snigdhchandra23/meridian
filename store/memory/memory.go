// Package memory is an in-memory implementation of every store capability.
// It is the reference backend: handy in tests and for embedding, and the
// behaviour other backends are checked against.
package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/store"
)

type version struct {
	info store.VersionInfo
	doc  []byte // canonical JSON
}

// Store keeps everything in memory. It is safe for concurrent use.
type Store struct {
	mu        sync.Mutex
	graphs    map[string][]version // oldest first
	weightSet map[[3]string]wsRow
	decisions []store.Decision
	now       func() time.Time
}

type wsRow struct {
	digest string
	doc    []byte
}

var (
	_ store.Store          = (*Store)(nil)
	_ store.Lister         = (*Store)(nil)
	_ store.WeightSetStore = (*Store)(nil)
	_ store.DecisionLog    = (*Store)(nil)
)

// New returns an empty Store.
func New() *Store {
	return &Store{
		graphs:    map[string][]version{},
		weightSet: map[[3]string]wsRow{},
		now:       time.Now,
	}
}

// Put implements store.Store.
func (s *Store) Put(_ context.Context, doc *graph.Document) (string, error) {
	if err := doc.Validate(); err != nil {
		return "", err
	}
	digest, err := doc.Digest()
	if err != nil {
		return "", err
	}
	canon, err := doc.Canonical()
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(canon)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.graphs[doc.Name] {
		if v.info.Version == doc.Version {
			if v.info.Digest == digest {
				return digest, nil
			}
			return "", store.ErrImmutable
		}
	}
	s.graphs[doc.Name] = append(s.graphs[doc.Name], version{
		info: store.VersionInfo{Version: doc.Version, Digest: digest, CreatedAt: s.now()},
		doc:  b,
	})
	return digest, nil
}

// Get implements store.Store.
func (s *Store) Get(_ context.Context, name, ref string) (*graph.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.graphs[name] {
		if v.info.Version == ref || v.info.Digest == ref {
			return graph.Parse(bytes.NewReader(v.doc)) // a fresh copy every time
		}
	}
	return nil, store.ErrNotFound
}

// Versions implements store.Lister.
func (s *Store) Versions(_ context.Context, name string) ([]store.VersionInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vs := s.graphs[name]
	if len(vs) == 0 {
		return nil, store.ErrNotFound
	}
	out := make([]store.VersionInfo, len(vs))
	for i, v := range vs {
		out[i] = v.info
	}
	return out, nil
}

// PutWeightSet implements store.WeightSetStore.
func (s *Store) PutWeightSet(_ context.Context, ws *graph.WeightSet) (string, error) {
	if err := ws.Validate(); err != nil {
		return "", err
	}
	digest, err := ws.Digest()
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(ws)
	if err != nil {
		return "", err
	}
	k := [3]string{ws.Graph, ws.Name, ws.Version}
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.weightSet[k]; ok {
		if old.digest == digest {
			return digest, nil
		}
		return "", store.ErrImmutable
	}
	s.weightSet[k] = wsRow{digest: digest, doc: b}
	return digest, nil
}

// GetWeightSet implements store.WeightSetStore.
func (s *Store) GetWeightSet(_ context.Context, graphName, name, version string) (*graph.WeightSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.weightSet[[3]string{graphName, name, version}]
	if !ok {
		return nil, store.ErrNotFound
	}
	return graph.ParseWeightSet(bytes.NewReader(row.doc))
}

// RecordDecision implements store.DecisionLog.
func (s *Store) RecordDecision(_ context.Context, d store.Decision) (string, error) {
	if d.GraphName == "" || d.InputsHash == "" {
		return "", fmt.Errorf("decision needs graph_name and inputs_hash")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d.ID = strconv.Itoa(len(s.decisions) + 1)
	if d.CreatedAt.IsZero() {
		d.CreatedAt = s.now()
	}
	d.Next = append([]string(nil), d.Next...)
	d.Trace = append(json.RawMessage(nil), d.Trace...)
	s.decisions = append(s.decisions, d)
	return d.ID, nil
}

// FindDecisions implements store.DecisionLog.
func (s *Store) FindDecisions(_ context.Context, graphName, inputsHash string, limit int) ([]store.Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.Decision
	for i := len(s.decisions) - 1; i >= 0; i-- { // newest first
		d := s.decisions[i]
		if d.GraphName == graphName && d.InputsHash == inputsHash {
			out = append(out, d)
			if limit > 0 && len(out) == limit {
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}
