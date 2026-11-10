package tailnet

import (
	"context"
	"fmt"
	"sync"
)

// Fake is an in-memory Source for tests. It is safe for concurrent use.
type Fake struct {
	mu    sync.Mutex
	St    Status
	Err   error
	Users map[string]int64 // ip -> user id; a missing ip returns an error
	calls int
}

func (f *Fake) Set(st Status, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.St, f.Err = st, err
}

// SetUsers replaces the address to user mapping.
func (f *Fake) SetUsers(users map[string]int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Users = users
}

func (f *Fake) Status(context.Context) (Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.St
	st.Peers = append([]Machine(nil), f.St.Peers...)
	return st, f.Err
}

func (f *Fake) WhoIs(_ context.Context, ip string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	id, ok := f.Users[ip]
	if !ok {
		return 0, fmt.Errorf("whois: unknown address %s", ip)
	}
	return id, nil
}

// Calls reports how many times WhoIs was called.
func (f *Fake) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}
