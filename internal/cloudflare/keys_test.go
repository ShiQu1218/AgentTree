package cloudflare

import (
	"crypto/rsa"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/cloudflare/cftest"
)

// gatedKeys holds every key download until release is closed and counts them.
func gatedKeys(fake *cftest.Fake, release <-chan struct{}, downloads *atomic.Int32) roundTripper {
	return func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == cftest.Team && r.URL.Path == certsPath {
			downloads.Add(1)
			<-release
		}
		return fake.RoundTrip(r)
	}
}

func callConcurrently(t *testing.T, l *Link, token string, release chan struct{}) {
	t.Helper()
	var wg sync.WaitGroup
	var refused atomic.Int32
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := l.Caller(token); !ok {
				refused.Add(1)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond) // let the callers reach the running download
	close(release)
	wg.Wait()
	if n := refused.Load(); n != 0 {
		t.Fatalf("%d concurrent requests were refused while keys downloaded", n)
	}
}

func TestConcurrentColdStartSharesOneKeyDownload(t *testing.T) {
	fake := cftest.New()
	release := make(chan struct{})
	var downloads atomic.Int32
	l := link(t, gatedKeys(fake, release, &downloads))
	callConcurrently(t, l, fake.Token("b.access", aud, nil), release)
	if n := downloads.Load(); n != 1 {
		t.Fatalf("keys downloaded %d times, want 1", n)
	}
}

func TestConcurrentKeyRotationSharesOneKeyDownload(t *testing.T) {
	fake := cftest.New()
	release := make(chan struct{})
	var downloads atomic.Int32
	l := link(t, gatedKeys(fake, release, &downloads))
	v := l.verifier
	v.mu.Lock()
	v.keys = map[string]*rsa.PublicKey{"retired": &fake.Key.PublicKey}
	v.fetched, v.tried = time.Now(), time.Now().Add(-2*keysRetry)
	v.mu.Unlock()
	callConcurrently(t, l, fake.Token("b.access", aud, nil), release)
	if n := downloads.Load(); n != 1 {
		t.Fatalf("keys downloaded %d times, want 1", n)
	}
}

func TestColdStartRecoversQuicklyFromAFailedDownload(t *testing.T) {
	fake := cftest.New()
	var failed atomic.Bool
	l := link(t, roundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == cftest.Team && !failed.Swap(true) {
			return reply(r, http.StatusBadGateway, nil), nil
		}
		return fake.RoundTrip(r)
	}))
	now := time.Now()
	l.verifier.now = func() time.Time { return now }
	token := fake.Token("b.access", aud, nil)
	if _, ok := l.Caller(token); ok {
		t.Fatal("token accepted without keys")
	}
	now = now.Add(coldRetry + time.Second)
	if _, ok := l.Caller(token); !ok {
		t.Fatal("a transient first download failure locked requests out")
	}
}
