package graph

import "testing"

func TestStatusBuiltin(t *testing.T) {
	typ := Builtins()["status"]
	if err := ValidateType(typ); err != nil {
		t.Fatal(err)
	}
	if typ.Face != "status" || len(typ.Inputs) != 1 || typ.Inputs[0] != (Port{Name: "status", Type: "status"}) || len(typ.Outputs) != 0 {
		t.Fatalf("status type: %+v", typ)
	}
	node := Node{Type: "status", Title: "Status", Inputs: map[string][]Ref{"status": {{Machine: "nREMOTE", Node: "engine", Port: "status"}}}}
	if err := Validate(node, self, Builtins()); err != nil {
		t.Fatal(err)
	}
	node.Inputs["status"] = append(node.Inputs["status"], Ref{Machine: "nREMOTE", Node: "other", Port: "status"})
	if err := Validate(node, self, Builtins()); err == nil {
		t.Fatal("accepted two status wires")
	}
}
