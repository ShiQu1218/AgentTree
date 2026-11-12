package resolve

import (
	"context"
	"testing"
)

func TestStatusRuntime(t *testing.T) {
	registry := NewRegistry()
	if err := RegisterBuiltins(registry, "nSELF"); err != nil {
		t.Fatal(err)
	}
	_, rt, ok := registry.runtime("status")
	if !ok {
		t.Fatal("status runtime is missing")
	}
	result, err := rt.Resolve(context.Background(), Request{})
	if err != nil || result.Status.State != StateOK || len(result.Outputs) != 0 {
		t.Fatalf("status result: %+v, %v", result, err)
	}
}
