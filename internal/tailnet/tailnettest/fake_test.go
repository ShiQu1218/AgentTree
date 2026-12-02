package tailnettest

import (
	"context"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/tailnet"
)

func TestFake(t *testing.T) {
	f := &Fake{Users: map[string]int64{"100.64.0.2": 7}}
	f.Set(tailnet.Status{Self: tailnet.Machine{ID: "nSELF"}}, nil)
	st, err := f.Status(context.Background())
	if err != nil || st.Self.ID != "nSELF" {
		t.Fatalf("status = %+v, err = %v", st, err)
	}
	if id, err := f.WhoIs(context.Background(), "100.64.0.2"); err != nil || id != 7 {
		t.Fatalf("id = %d, err = %v", id, err)
	}
	if _, err := f.WhoIs(context.Background(), "100.64.0.50"); err == nil {
		t.Fatal("expected an error for an unknown address")
	}
	if f.Calls() != 2 {
		t.Fatalf("calls = %d", f.Calls())
	}
}
