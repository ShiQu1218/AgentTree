package tailnet

import (
	"context"
	"errors"
	"testing"
)

func TestCauseNamesWhatThePersonMustDo(t *testing.T) {
	for _, tc := range []struct {
		state, want string
	}{
		{"Stopped", CauseStopped},
		{"NeedsLogin", CauseSignedOut},
		{"NoState", CauseSignedOut},
		{"NeedsMachineAuth", CauseSignedOut},
		{"Starting", CauseStarting},
		{"Weird", ""},
	} {
		_, err := parseStatus([]byte(`{"BackendState":"` + tc.state + `"}`))
		if err == nil || !errors.Is(err, ErrUnavailable) {
			t.Fatalf("%s: err = %v", tc.state, err)
		}
		if got := Cause(err); got != tc.want {
			t.Errorf("%s: Cause = %q, want %q", tc.state, got, tc.want)
		}
	}
}

func TestCauseOfAMissingProgram(t *testing.T) {
	t.Setenv("PATH", "")
	_, err := (&cli{bin: "agenttree-no-such-tailscale"}).Status(context.Background())
	if !errors.Is(err, ErrUnavailable) || Cause(err) != CauseNotInstalled {
		t.Fatalf("err = %v, Cause = %q", err, Cause(err))
	}
}

func TestCauseOfOtherErrors(t *testing.T) {
	if got := Cause(errors.New("boom")); got != "" {
		t.Fatalf("Cause = %q", got)
	}
	if got := Cause(nil); got != "" {
		t.Fatalf("Cause(nil) = %q", got)
	}
}
