package engine

import (
	"encoding/json"

	"github.com/akhiljns/meridian/store"
)

// DecisionOf builds the record to persist for a result: ids, the inputs hash,
// the ranked next options and the trace. It holds no facts.
func DecisionOf(res *Result) (store.Decision, error) {
	tr, err := json.Marshal(res.Trace)
	if err != nil {
		return store.Decision{}, err
	}
	d := store.Decision{
		GraphName:  res.GraphName,
		Version:    res.Version,
		Digest:     res.Digest,
		InputsHash: res.InputsHash,
		Trace:      tr,
	}
	if res.WeightSet != nil {
		d.WeightSetDigest = res.WeightSet.Digest
	}
	for _, n := range res.Next {
		d.Next = append(d.Next, n.ID)
	}
	return d, nil
}
