package main

import (
	"bytes"
	"strings"
	"testing"
)

const (
	g = "../../examples/credit/graph.json"
	c = "../../examples/credit/cases.json"
	w = "../../examples/credit/weightset.json"
)

func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var b bytes.Buffer
	err := run(args, &b)
	return b.String(), err
}

func TestValidateDigestTest(t *testing.T) {
	if out, err := runCLI(t, "validate", g); err != nil || !strings.HasPrefix(out, "ok sha256:") {
		t.Errorf("validate: %q %v", out, err)
	}
	if out, err := runCLI(t, "digest", g); err != nil || !strings.HasPrefix(out, "sha256:") {
		t.Errorf("digest: %q %v", out, err)
	}
	if out, err := runCLI(t, "test", g, c); err != nil || strings.Count(out, "PASS") != 5 {
		t.Errorf("test: %q %v", out, err)
	}
}

func TestTestWithWeightSetChangesOutcomes(t *testing.T) {
	// The golden cases assume default weights, so a weight set that reorders must fail them.
	out, err := runCLI(t, "test", "-weights", w, g, c)
	if err == nil || !strings.Contains(out, "FAIL") {
		t.Errorf("want failures with the enquiry-focus weights, got %q %v", out, err)
	}
}

func TestGraphFormats(t *testing.T) {
	mm, err := runCLI(t, "graph", g)
	if err != nil || !strings.HasPrefix(mm, "flowchart LR") {
		t.Errorf("mermaid: %q %v", mm, err)
	}
	dot, err := runCLI(t, "graph", "-format", "dot", g)
	if err != nil || !strings.HasPrefix(dot, "digraph") {
		t.Errorf("dot: %q %v", dot, err)
	}
	if _, err := runCLI(t, "graph", "-format", "svg", g); err == nil || !strings.Contains(err.Error(), "Export SVG") {
		t.Errorf("svg should point at the viewer, got %v", err)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"nope"}, {"validate"}, {"eval", g}, {"graph", "-bogus", g}} {
		if _, err := runCLI(t, args...); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}

func TestServeRefusesNonLoopbackWithoutOptIn(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", ":0", "192.168.1.5:0", "example.com:80"} {
		_, err := runCLI(t, "serve", "-addr", addr, g)
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Errorf("%s: err = %v, want a loopback refusal", addr, err)
		}
	}
	if _, err := runCLI(t, "serve", "-addr", "127.0.0.1:0", "-store", t.TempDir(), "no-such-graph"); err == nil {
		t.Error("an unknown graph must be an error, not a server")
	}
}
