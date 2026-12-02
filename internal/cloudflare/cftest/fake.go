// Package cftest holds a fake Cloudflare Access for tests. Only tests import
// it, so its token signer never ships in the AgentTree binary.
package cftest

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"sync"
	"time"
)

// Team is the team domain a Fake signs for.
const Team = "test.cloudflareaccess.com"

// Copies of the Cloudflare protocol constants in package cloudflare. Importing
// that package here would stop its own tests from using this fake.
const (
	tokenHeader        = "Cf-Access-Jwt-Assertion"
	clientIDHeader     = "Cf-Access-Client-Id"
	clientSecretHeader = "Cf-Access-Client-Secret"
	certsPath          = "/cdn-cgi/access/certs"
	keyBits            = 2048
)

type fakeOrigin struct{ addr, audience string }

// Fake stands in for Cloudflare in tests. As a Config.Transport it publishes
// signing keys, checks service tokens, and carries a request for a served
// hostname to a local listener with a signed token attached.
type Fake struct {
	Key *rsa.PrivateKey // the signing key; tests may swap it

	mu      sync.Mutex
	Calls   int               // requests for the signing keys
	secrets map[string]string // service token Client ID -> secret
	origins map[string]fakeOrigin
}

// New returns a Fake with a fresh signing key.
func New() *Fake {
	key, err := rsa.GenerateKey(rand.Reader, keyBits)
	if err != nil {
		panic(err)
	}
	return &Fake{Key: key, secrets: map[string]string{}, origins: map[string]fakeOrigin{}}
}

// Issue registers a service token.
func (f *Fake) Issue(clientID, secret string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secrets[clientID] = secret
}

// Serve routes hostname to a local listener, as a tunnel would.
func (f *Fake) Serve(hostname, audience, addr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.origins[hostname] = fakeOrigin{addr: addr, audience: audience}
}

// Token signs the claims Access issues to a service token; edit may change them.
func (f *Fake) Token(clientID, audience string, edit func(claims map[string]any)) string {
	now := time.Now().Unix()
	claims := map[string]any{"type": "app", "aud": []string{audience}, "iss": "https://" + Team, "iat": now, "exp": now + 300, "common_name": clientID, "sub": ""}
	if edit != nil {
		edit(claims)
	}
	return Sign(f.Key, map[string]any{"alg": "RS256", "kid": "fake", "typ": "JWT"}, claims)
}

// Sign builds a token from any header and claims, for tests of bad tokens.
func Sign(key *rsa.PrivateKey, header, claims map[string]any) string {
	part := func(v any) string {
		raw, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	signed := part(header) + "." + part(claims)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		panic(err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func (f *Fake) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	origin, served := f.origins[r.URL.Host]
	secret, issued := f.secrets[r.Header.Get(clientIDHeader)]
	if r.URL.Host == Team {
		f.Calls++
	}
	f.mu.Unlock()
	if r.URL.Host == Team && r.URL.Path == certsPath {
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.Key.E)).Bytes())
		n := base64.RawURLEncoding.EncodeToString(f.Key.N.Bytes())
		raw, _ := json.Marshal(map[string]any{"keys": []map[string]string{{"kid": "fake", "kty": "RSA", "alg": "RS256", "e": e, "n": n}}})
		return reply(r, http.StatusOK, raw), nil
	}
	if !served {
		return reply(r, http.StatusBadGateway, nil), nil
	}
	if !issued || secret != r.Header.Get(clientSecretHeader) {
		return reply(r, http.StatusForbidden, nil), nil
	}
	out := r.Clone(r.Context())
	out.URL.Scheme, out.URL.Host, out.Host = "http", origin.addr, r.URL.Host
	out.Header.Set(tokenHeader, f.Token(r.Header.Get(clientIDHeader), origin.audience, nil))
	// Assumed, not documented by Cloudflare: Access keeps the secret to itself.
	out.Header.Del(clientIDHeader)
	out.Header.Del(clientSecretHeader)
	return http.DefaultTransport.RoundTrip(out)
}

func reply(r *http.Request, status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}
}
