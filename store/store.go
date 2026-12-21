// Package store defines where Meridian data lives, as small capability
// interfaces. A backend implements Store and any of the optional ones it can
// support; callers combine backends freely (for example graph versions in one
// database and embeddings in another).
//
// Evaluation never touches a store. The engine runs on an in-memory snapshot
// loaded through Store.Get, so a backend only affects persistence, analysis
// and search, never results.
//
// Every backend should pass the suites in package storetest.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/akhiljns/meridian/graph"
)

// ErrNotFound is returned when a graph version or weight set does not exist.
var ErrNotFound = errors.New("not found")

// ErrImmutable is returned when a Put would change an existing version.
var ErrImmutable = errors.New("version already exists with different content")

// Store reads and writes graph versions. It is the one required capability.
type Store interface {
	// Get returns a graph by name and ref. ref is a version string or a
	// digest ("sha256:..."). A missing graph is ErrNotFound.
	Get(ctx context.Context, name, ref string) (*graph.Document, error)
	// Put saves a version and returns its digest. Putting identical content
	// again is a no-op; different content under an existing version is
	// ErrImmutable. Stored content is the canonical form.
	Put(ctx context.Context, doc *graph.Document) (digest string, err error)
}

// VersionInfo describes one stored version.
type VersionInfo struct {
	Version   string    `json:"version"`
	Digest    string    `json:"digest"`
	CreatedAt time.Time `json:"created_at"`
}

// Lister lists the versions of a graph.
type Lister interface {
	// Versions returns every version of name, oldest first. An unknown graph
	// is ErrNotFound.
	Versions(ctx context.Context, name string) ([]VersionInfo, error)
}

// WeightSetStore persists weight sets. Weight sets are immutable like graphs.
type WeightSetStore interface {
	PutWeightSet(ctx context.Context, ws *graph.WeightSet) (digest string, err error)
	GetWeightSet(ctx context.Context, graphName, name, version string) (*graph.WeightSet, error)
}

// Decision is an auditable record of one evaluation. It holds ids, a one-way
// hash of the inputs and the trace; it never holds the facts themselves.
type Decision struct {
	ID              string          `json:"id,omitempty"`
	GraphName       string          `json:"graph_name"`
	Version         string          `json:"version"`
	Digest          string          `json:"digest"`
	WeightSetDigest string          `json:"weight_set_digest,omitempty"`
	InputsHash      string          `json:"inputs_hash"`
	Next            []string        `json:"next,omitempty"`
	Trace           json.RawMessage `json:"trace,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
}

// DecisionLog persists decision records.
type DecisionLog interface {
	// RecordDecision stores d and returns its id. CreatedAt is set by the
	// backend if zero.
	RecordDecision(ctx context.Context, d Decision) (id string, err error)
	// FindDecisions returns the records for a graph and inputs hash, newest
	// first, at most limit (no limit if limit <= 0).
	FindDecisions(ctx context.Context, graphName, inputsHash string, limit int) ([]Decision, error)
}
