package cloudflare

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	maxTokenBytes = 16 << 10
	maxCertsBytes = 1 << 20
	minKeyBits    = 2048
	// Access rotates its signing key every six weeks and keeps the previous one for seven days.
	keysTTL = time.Hour
	// An unknown key ID triggers at most one download per interval.
	keysRetry = time.Minute
	// Without any keys yet, every request fails, so a failed first download is retried sooner.
	coldRetry = time.Second
	clockSkew = time.Minute
)

// verifier checks tokens signed by one Access team for one application.
type verifier struct {
	issuer, audience, certsURL string
	client                     *http.Client
	now                        func() time.Time

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time // last successful download
	tried   time.Time // last download attempt
	// inFlight is closed when the running download ends; nil when none runs.
	inFlight chan struct{}
}

// A nil transport means the default one.
func newVerifier(issuer, audience, certsURL string, transport http.RoundTripper) *verifier {
	return &verifier{
		issuer: issuer, audience: audience, certsURL: certsURL, now: time.Now,
		client: &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// audiences accepts both forms the "aud" claim may take.
type audiences []string

func (a *audiences) UnmarshalJSON(raw []byte) error {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		*a = audiences{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

// verify returns the service token Client ID a valid token was issued to.
func (v *verifier) verify(token string) (string, error) {
	if token == "" || len(token) > maxTokenBytes {
		return "", errors.New("no usable token")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("not a signed token")
	}
	var header struct{ Alg, Kid string }
	if err := decodePart(parts[0], &header); err != nil {
		return "", err
	}
	// Only the algorithm Access signs with. Never let the token choose another.
	if header.Alg != "RS256" || header.Kid == "" {
		return "", errors.New("unexpected signing algorithm")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", errors.New("malformed signature")
	}
	key, err := v.key(header.Kid)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature); err != nil {
		return "", errors.New("bad signature")
	}
	var claims struct {
		Iss        string    `json:"iss"`
		Aud        audiences `json:"aud"`
		Exp        float64   `json:"exp"`
		Nbf        float64   `json:"nbf"`
		Sub        string    `json:"sub"`
		CommonName string    `json:"common_name"`
	}
	if err := decodePart(parts[1], &claims); err != nil {
		return "", err
	}
	now := float64(v.now().Unix())
	switch {
	case claims.Iss != v.issuer:
		return "", errors.New("issued by another team")
	case !contains(claims.Aud, v.audience):
		return "", errors.New("issued for another application")
	case claims.Exp == 0 || now >= claims.Exp:
		return "", errors.New("expired")
	case claims.Nbf != 0 && now+clockSkew.Seconds() < claims.Nbf:
		return "", errors.New("not valid yet")
	// A service token has a Client ID and no user. A person's sign-in is never a peer.
	case claims.CommonName == "" || claims.Sub != "":
		return "", errors.New("not a service token")
	}
	return claims.CommonName, nil
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func decodePart(part string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil || json.Unmarshal(raw, v) != nil {
		return errors.New("malformed token")
	}
	return nil
}

// key returns the signing key with this ID, downloading the team's keys when
// they are old or the ID is new.
func (v *verifier) key(kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	now := v.now()
	key := v.keys[kid]
	stale := key == nil || now.Sub(v.fetched) > keysTTL
	if key == nil && v.inFlight != nil {
		// A download is running and may bring this key; wait for it rather than refuse.
		wait := v.inFlight
		v.mu.Unlock()
		<-wait
		v.mu.Lock()
		key = v.keys[kid]
		v.mu.Unlock()
		if key == nil {
			return nil, errors.New("unknown signing key")
		}
		return key, nil
	}
	retry := keysRetry
	if len(v.keys) == 0 {
		retry = coldRetry
	}
	refresh := stale && v.inFlight == nil && now.Sub(v.tried) > retry
	if refresh {
		v.tried = now
		v.inFlight = make(chan struct{})
	}
	v.mu.Unlock()
	if refresh {
		// Downloaded without the lock, so requests with a known key are not held up.
		keys, err := v.fetch()
		v.mu.Lock()
		if err == nil {
			// Replacing the set drops keys Access has retired.
			v.keys, v.fetched, key = keys, now, keys[kid]
		}
		close(v.inFlight)
		v.inFlight = nil
		v.mu.Unlock()
		if err != nil && key == nil {
			return nil, fmt.Errorf("download signing keys: %w", err)
		}
		// shortcut: a failed refresh keeps the previous keys, upgrade to expiring them if Access ever revokes a key early
	}
	if key == nil {
		return nil, errors.New("unknown signing key")
	}
	return key, nil
}

func (v *verifier) fetch() (map[string]*rsa.PublicKey, error) {
	// Not the caller's context: one request must not be able to cancel a download others wait for.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.certsURL, nil)
	if err != nil {
		return nil, err
	}
	res, err := v.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", res.StatusCode)
	}
	var doc struct {
		Keys []struct{ Kid, Kty, N, E string }
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxCertsBytes)).Decode(&doc); err != nil {
		return nil, errors.New("the reply is not a key set")
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range doc.Keys {
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if k.Kid == "" || k.Kty != "RSA" || errN != nil || errE != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if key.N.BitLen() < minKeyBits || key.E < 3 || key.E%2 == 0 {
			continue
		}
		keys[k.Kid] = key
	}
	if len(keys) == 0 {
		return nil, errors.New("the key set has no usable key")
	}
	return keys, nil
}
