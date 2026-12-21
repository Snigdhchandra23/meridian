package credit_test

import (
	"context"
	"os"
	"testing"

	"github.com/akhiljns/meridian/engine"
	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/meridiantest"
)

func load(t *testing.T) *engine.Engine {
	t.Helper()
	f, err := os.Open("graph.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	doc, err := graph.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := engine.Compile(doc)
	if err != nil {
		t.Fatal(err)
	}
	return eng
}

func TestGolden(t *testing.T) {
	cases, err := meridiantest.LoadCases("cases.json")
	if err != nil {
		t.Fatal(err)
	}
	meridiantest.Run(t, load(t), cases)
}

// A weight set changes the ranking without changing the graph version.
func TestWeightSet(t *testing.T) {
	eng := load(t)
	f, err := os.Open("weightset.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ws, err := graph.ParseWeightSet(f)
	if err != nil {
		t.Fatal(err)
	}
	tuned, err := eng.WithWeightSet(ws)
	if err != nil {
		t.Fatal(err)
	}
	facts := map[string]any{"overdue_amount": 5000, "card_utilisation_pct": 80, "enquiries_6m": 4,
		"has_dormant_card": false, "active_loans": 1, "has_pay_in_3": false}

	base, _ := eng.Evaluate(context.Background(), facts)
	got, err := tuned.Evaluate(context.Background(), facts)
	if err != nil {
		t.Fatal(err)
	}
	if base.Next[0].ID != "clear_overdue" {
		t.Errorf("baseline first = %s", base.Next[0].ID)
	}
	if got.Next[0].ID != "no_new_enquiries" || got.Next[0].Score != 150 {
		t.Errorf("tuned first = %+v, want no_new_enquiries at 150", got.Next[0])
	}
	if got.Digest != base.Digest || got.WeightSet == nil {
		t.Error("graph digest must be unchanged and the weight set recorded")
	}
}
