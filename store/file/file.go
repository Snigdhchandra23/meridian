// Package file is a Store backed by a directory: <dir>/<name>/<version>.json.
package file

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/store"
)

// Store keeps graph versions as JSON files.
type Store struct{ Dir string }

var (
	_ store.Store  = (*Store)(nil)
	_ store.Lister = (*Store)(nil)
)

// New returns a Store rooted at dir.
func New(dir string) *Store { return &Store{Dir: dir} }

func safe(s string) error {
	if s == "" || strings.ContainsAny(s, `/\`) || s == "." || s == ".." || strings.Contains(s, "..") {
		return fmt.Errorf("invalid name or version %q", s)
	}
	return nil
}

func (s *Store) path(name, version string) string {
	return filepath.Join(s.Dir, name, version+".json")
}

// Get loads by version, or by digest if ref starts with "sha256:".
func (s *Store) Get(ctx context.Context, name, ref string) (*graph.Document, error) {
	if err := safe(name); err != nil {
		return nil, err
	}
	if strings.HasPrefix(ref, "sha256:") {
		return s.byDigest(name, ref)
	}
	if err := safe(ref); err != nil {
		return nil, err
	}
	return s.read(s.path(name, ref))
}

func (s *Store) read(p string) (*graph.Document, error) {
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return graph.Parse(f)
}

func (s *Store) byDigest(name, digest string) (*graph.Document, error) {
	entries, err := os.ReadDir(filepath.Join(s.Dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		d, err := s.read(filepath.Join(s.Dir, name, e.Name()))
		if err != nil {
			continue
		}
		if got, err := d.Digest(); err == nil && got == digest {
			return d, nil
		}
	}
	return nil, store.ErrNotFound
}

// Put writes the canonical form of doc. Versions are immutable.
func (s *Store) Put(ctx context.Context, doc *graph.Document) (string, error) {
	if err := doc.Validate(); err != nil {
		return "", err
	}
	if err := safe(doc.Name); err != nil {
		return "", err
	}
	if err := safe(doc.Version); err != nil {
		return "", err
	}
	digest, err := doc.Digest()
	if err != nil {
		return "", err
	}
	p := s.path(doc.Name, doc.Version)
	if existing, err := s.read(p); err == nil {
		have, _ := existing.Digest()
		if have == digest {
			return digest, nil
		}
		return "", store.ErrImmutable
	} else if !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	canon, err := doc.Canonical()
	if err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(canon, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	// O_EXCL keeps two concurrent writers from overwriting each other.
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return "", err
	}
	return digest, f.Close()
}

// Versions lists the stored versions of name, oldest first (by file time,
// then version). Files are canonical, so the digest is recomputed from them.
func (s *Store) Versions(ctx context.Context, name string) ([]store.VersionInfo, error) {
	if err := safe(name); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(s.Dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var out []store.VersionInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		d, err := s.read(filepath.Join(s.Dir, name, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		dg, err := d.Digest()
		if err != nil {
			return nil, err
		}
		fi, err := e.Info()
		if err != nil {
			return nil, err
		}
		out = append(out, store.VersionInfo{Version: d.Version, Digest: dg, CreatedAt: fi.ModTime().UTC().Truncate(time.Millisecond)})
	}
	if len(out) == 0 {
		return nil, store.ErrNotFound
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].Version < out[j].Version
	})
	return out, nil
}
