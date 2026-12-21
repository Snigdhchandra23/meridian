package storetest_test

import (
	"testing"

	"github.com/akhiljns/meridian/analysis"
	"github.com/akhiljns/meridian/embed/memory"
	"github.com/akhiljns/meridian/store/file"
	memstore "github.com/akhiljns/meridian/store/memory"
	"github.com/akhiljns/meridian/storetest"
)

// The in-memory and file backends are the reference implementations, so the
// suite is first run against them.

func newMem(*testing.T) *memstore.Store { return memstore.New() }
func newFile(t *testing.T) *file.Store  { return file.New(t.TempDir()) }

func TestMemoryBackend(t *testing.T) {
	storetest.Store(t, newMem)
	storetest.Versions(t, newMem)
	storetest.WeightSets(t, newMem)
	storetest.Decisions(t, newMem)
	storetest.Analyzer(t, newMem, func(_ *testing.T, s *memstore.Store) analysis.Analyzer { return analysis.Reference(s) })
	storetest.Index(t, newMem, func(*testing.T, *memstore.Store) *memory.Index { return memory.New() }, 3)
}

func TestFileBackend(t *testing.T) {
	storetest.Store(t, newFile)
	storetest.Versions(t, newFile)
	storetest.Analyzer(t, newFile, func(_ *testing.T, s *file.Store) analysis.Analyzer { return analysis.Reference(s) })
}
