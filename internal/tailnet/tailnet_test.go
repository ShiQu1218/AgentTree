package tailnet

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseStatus(t *testing.T) {
	st, err := parseStatus(read(t, "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := Machine{ID: "nSELF", Name: "alpha", DNSName: "alpha.example.ts.net", OS: "windows", IP: "100.64.0.1", UserID: 7, Online: true}
	if st.Self != want {
		t.Fatalf("self = %+v, want %+v", st.Self, want)
	}
	var ids []string
	for _, p := range st.Peers {
		ids = append(ids, p.ID)
	}
	if !reflect.DeepEqual(ids, []string{"nA", "nB", "nX"}) {
		t.Fatalf("peer ids = %v", ids)
	}
}

func TestParseStatusNotRunning(t *testing.T) {
	_, err := parseStatus([]byte(`{"BackendState":"NeedsLogin"}`))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestParseStatusGarbage(t *testing.T) {
	_, err := parseStatus([]byte("not json"))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestParseWhoIs(t *testing.T) {
	id, err := parseWhoIs(read(t, "whois.json"))
	if err != nil || id != 7 {
		t.Fatalf("id = %d, err = %v", id, err)
	}
}

func TestParseWhoIsGarbage(t *testing.T) {
	if _, err := parseWhoIs([]byte(`{}`)); err == nil {
		t.Fatal("expected an error for a missing user profile")
	}
}

func TestCLIMissingBinary(t *testing.T) {
	s := &cli{bin: "tailscale-does-not-exist"}
	_, err := s.Status(context.Background())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}
