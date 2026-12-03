package resolve

import (
	"encoding/json"
	"errors"
)

// A machine's snapshot event carries its nodes, node types and states, and a
// peer drops an event over event.MaxBytes, showing the machine offline. The
// nodes are capped by store.MaxNodesBytes; these cap the other two parts.
const (
	MaxStatesBytes = 1 << 20
	MaxTypesBytes  = 512 << 10
)

var ErrTypesLimit = errors.New("node types size limit reached")

// tooLarge replaces a state that would push all states past MaxStatesBytes.
// It is small and fixed, so even one per node keeps the snapshot bounded.
func tooLarge() State {
	return State{Outputs: map[string]Output{}, Status: Status{State: StateError,
		Message: "The outputs of the nodes on this computer are too large to share with other computers. Shrink or delete some."}}
}

// stateSize is a state's share of the encoded states map, including its key.
func stateSize(id string, s State) int {
	raw, err := json.Marshal(s)
	if err != nil {
		return MaxStatesBytes + 1
	}
	return len(raw) + len(id) + len(`"":,`)
}
