package file_test

import (
	"context"
	"errors"
	"testing"

	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/store"
	"github.com/akhiljns/meridian/store/file"
)

func TestPutGetImmutable(t *testing.T) {
	ctx := context.Background()
	s := file.New(t.TempDir())
	d := &graph.Document{Name: "g", Version: "1", Nodes: []graph.Node{{ID: "a"}}}

	dg, err := s.Put(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.Put(ctx, d); err != nil || again != dg {
		t.Fatalf("idempotent put: %v %v", again, err)
	}
	changed := &graph.Document{Name: "g", Version: "1", Nodes: []graph.Node{{ID: "b"}}}
	if _, err := s.Put(ctx, changed); !errors.Is(err, store.ErrImmutable) {
		t.Fatalf("want ErrImmutable, got %v", err)
	}
	for _, ref := range []string{"1", dg} {
		got, err := s.Get(ctx, "g", ref)
		if err != nil {
			t.Fatalf("get %s: %v", ref, err)
		}
		if gd, _ := got.Digest(); gd != dg {
			t.Errorf("digest mismatch for %s", ref)
		}
	}
	if _, err := s.Get(ctx, "g", "2"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
	if _, err := s.Get(ctx, "../etc", "1"); err == nil {
		t.Error("path traversal must be rejected")
	}
}
