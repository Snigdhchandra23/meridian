// Package trace records why an evaluation produced its result.
package trace

// Node outcomes.
const (
	// Eligible: applies, scored, not pruned.
	Eligible = "eligible"
	// NotApplicable: applies_when was false.
	NotApplicable = "not_applicable"
	// BelowMinScore: scored under settings.min_score.
	BelowMinScore = "below_min_score"
	// Error: an expression failed to evaluate; the node was dropped.
	Error = "error"
)

// Node explains one node.
type Node struct {
	ID      string             `json:"id"`
	Outcome string             `json:"outcome"`
	Weights map[string]float64 `json:"weights,omitempty"`
	Score   float64            `json:"score,omitempty"`
	// Reached is true if the node appears in the result forest. An eligible
	// node that is not reached was cut by depth or beam limits.
	Reached bool   `json:"reached"`
	Error   string `json:"error,omitempty"`
}

// Edge explains one evaluated edge.
type Edge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Type  string `json:"type"`
	Fired bool   `json:"fired"`
	Error string `json:"error,omitempty"`
}

// Trace is the full explanation of one evaluation.
type Trace struct {
	// Nodes describe every node against the initial facts.
	Nodes []Node `json:"nodes"`
	// Edges lists each distinct condition outcome seen during expansion. For
	// requires, excludes and boosts edges, Fired means the condition held
	// (true when there is none).
	Edges []Edge `json:"edges,omitempty"`
	// Warnings are failures that dropped something without failing the
	// evaluation, such as an effect that could not be computed.
	Warnings []string `json:"warnings,omitempty"`
}
