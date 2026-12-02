package daemon

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/cloudflare"
	"github.com/ShiQu1218/AgentTree/internal/cloudflare/cftest"
	"github.com/ShiQu1218/AgentTree/internal/event"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/tailnet/tailnettest"
)

// cfMachine is one computer that uses Cloudflare only.
type cfMachine struct {
	*running
	id, host, listen, audience, client string
}

func (m cfMachine) peer() cloudflare.Peer {
	return cloudflare.Peer{Machine: m.id, Hostname: m.host, ClientID: m.client}
}

// request reaches the Cloudflare listener directly, as cloudflared or any local program can.
func (m cfMachine) request(t *testing.T, method, path, body, host, token string) int {
	t.Helper()
	req, _ := http.NewRequest(method, "http://"+m.listen+path, strings.NewReader(body))
	req.Host = host
	if token != "" {
		req.Header.Set(cloudflare.TokenHeader, token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// cfNetwork starts one Cloudflare-only daemon per name; each lists all the others.
func cfNetwork(t *testing.T, fake *cftest.Fake, names ...string) []cfMachine {
	t.Helper()
	machines := make([]cfMachine, len(names))
	for i, name := range names {
		machines[i] = cfMachine{
			id: "cf" + name, host: name + ".example.com", client: name + ".access", audience: "aud-" + name,
			listen: "127.0.0.1:" + strconv.Itoa(freePort(t)),
		}
		fake.Issue(machines[i].client, "secret-"+name)
		fake.Serve(machines[i].host, machines[i].audience, machines[i].listen)
	}
	down := &tailnettest.Fake{}
	down.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	for i, m := range machines {
		cfg := &cloudflare.Config{
			TeamDomain: cftest.Team, Audience: m.audience, Hostname: m.host, Listen: m.listen,
			ClientID: m.client, ClientSecret: "secret-" + names[i], WithoutTailscale: true, Transport: fake,
		}
		for j, other := range machines {
			if j != i {
				cfg.Peers = append(cfg.Peers, other.peer())
			}
		}
		dir := t.TempDir()
		if err := saveIdentity(dir, identity{Machine: m.id, Name: names[i]}); err != nil {
			t.Fatal(err)
		}
		machines[i].running = start(t, down, freePort(t), dir, func(o *Options) { o.Cloudflare = cfg })
	}
	return machines
}

func TestCloudflarePeersWorkWithoutTailscale(t *testing.T) {
	fake := cftest.New()
	net := cfNetwork(t, fake, "a", "b")
	a, b := net[0], net[1]
	eventually(t, "A sees B online", func() bool { return stateOf(a.machines(), "cfb") == "online" })
	eventually(t, "B sees A online", func() bool { return stateOf(b.machines(), "cfa") == "online" })
	ch := a.events()
	waitEvent(t, ch, "B snapshot", func(e event.Event) bool { return e.Type == "snapshot" && e.Machine == "cfb" })
	// The first snapshot is cached; subscribing may then replace B's stream with one
	// carrying load readings. A write during that swap reaches A only inside the new
	// snapshot, so wait for the live stream before writing.
	waitEvent(t, ch, "live stream from B", func(e event.Event) bool { return e.Type == "metrics" && e.Machine == "cfb" })
	body := `{"type":"load","title":"Load","inputs":{"host":[{"machine":"cfb","node":"computer","port":"host"}]}}`
	if status, raw := a.do("POST", "/api/v1/m/cfb/nodes", body); status != 201 {
		t.Fatalf("write through Cloudflare: %d %s", status, raw)
	}
	waitEvent(t, ch, "node event from B", func(e event.Event) bool { return e.Type == "node" && e.Machine == "cfb" })
	// A Cloudflare-only computer does not report Tailscale as missing.
	// Load readings start after everything a new canvas is told up front.
	waitEvent(t, b.events(), "load readings without a Tailscale report", func(e event.Event) bool {
		if e.Type == "tailnet" {
			t.Fatal("a Cloudflare-only computer reported on Tailscale")
		}
		return e.Type == "metrics" && e.Machine == "cfb"
	})
}

func TestCloudflareListenerAcceptsOnlyListedPeers(t *testing.T) {
	fake := cftest.New()
	net := cfNetwork(t, fake, "a", "b")
	a, b := net[0], net[1]
	fromA := fake.Token(a.client, b.audience, nil)
	const info = "/api/v1/local/info"
	for _, tc := range []struct {
		name, host, token string
		want              int
	}{
		{"listed peer", b.host, fromA, 200},
		{"no token", b.host, "", 403},
		{"the loopback token is not a peer", b.host, b.token, 403},
		{"token for another computer's application", b.host, fake.Token(a.client, a.audience, nil), 403},
		{"unlisted service token", b.host, fake.Token("c.access", b.audience, nil), 403},
		{"B's own service token", b.host, fake.Token(b.client, b.audience, nil), 403},
		{"a signed-in person", b.host, fake.Token(a.client, b.audience, func(c map[string]any) { c["sub"] = "user" }), 403},
		{"expired", b.host, fake.Token(a.client, b.audience, func(c map[string]any) { c["exp"] = 1 }), 403},
		{"another hostname", "evil.example.com", fromA, 403},
		{"the listener's own address", b.listen, fromA, 403},
	} {
		if got := b.request(t, "GET", info, "", tc.host, tc.token); got != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, got, tc.want)
		}
	}
	// The loopback token opens the canvas, never the Cloudflare listener.
	req, _ := http.NewRequest("GET", "http://"+b.listen+info, nil)
	req.Host = b.host
	req.Header.Set("Authorization", "Bearer "+b.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("loopback token on the Cloudflare listener: %d", res.StatusCode)
	}
}

func TestCloudflarePeerIsRemoteNotLocal(t *testing.T) {
	fake := cftest.New()
	net := cfNetwork(t, fake, "a", "b", "c")
	a, b, c := net[0], net[1], net[2]
	fromA, fromC := fake.Token(a.client, b.audience, nil), fake.Token(c.client, b.audience, nil)
	// Settings change only on the computer's own loopback canvas.
	if got := b.request(t, "PATCH", "/api/v1/local/access/settings", `{"allowAccess":"on","folders":[]}`, b.host, fromA); got != 403 {
		t.Fatalf("a peer changed access settings: %d", got)
	}
	if got := b.request(t, "PATCH", "/api/v1/local/screen/settings", `{}`, b.host, fromA); got != 403 {
		t.Fatalf("a peer changed screen settings: %d", got)
	}
	// Remote plugin installation is off by default.
	if got := b.request(t, "POST", "/api/v1/local/plugins", `{}`, b.host, fromA); got != 403 {
		t.Fatalf("a peer installed a plugin: %d", got)
	}
	// A grant belongs to the computer the token names, whatever the body claims.
	grant := func(token, consumer string) int {
		return b.request(t, "POST", "/api/v1/local/access/grants", `{"consumer":{"machine":"`+consumer+`","node":"agent"}}`, b.host, token)
	}
	for _, tc := range []struct {
		name, token, consumer string
		want                  int
	}{
		{"A for itself", fromA, a.id, 200},
		{"C for itself", fromC, c.id, 200},
		{"C posing as A", fromC, a.id, 403},
		{"A posing as B", fromA, b.id, 403},
	} {
		if got := grant(tc.token, tc.consumer); got != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestStandaloneIdentityIsGeneratedOnce(t *testing.T) {
	fake := cftest.New()
	dir := t.TempDir()
	down := &tailnettest.Fake{}
	down.Set(tailnet.Status{}, tailnet.ErrUnavailable)
	cfg := func(o *Options) {
		o.Cloudflare = &cloudflare.Config{
			TeamDomain: cftest.Team, Audience: "aud", Hostname: "a.example.com", Listen: "127.0.0.1:" + strconv.Itoa(freePort(t)),
			ClientID: "a.access", ClientSecret: "secret", WithoutTailscale: true, Transport: fake,
		}
	}
	first := start(t, down, freePort(t), dir, cfg)
	id := first.machines()[0].ID
	if !strings.HasPrefix(id, "cf") || len(id) != 18 {
		t.Fatalf("generated machine ID %q", id)
	}
	first.stop()
	second := start(t, down, freePort(t), dir, cfg)
	if got := second.machines()[0].ID; got != id {
		t.Fatalf("machine ID changed from %q to %q", id, got)
	}
}

func TestBrokenCloudflareSetupLeavesTheCanvasWorking(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, cloudflare.FileName), []byte(`{"teamDomain":"evil.example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &tailnettest.Fake{Users: users(7)}
	fake.Set(tailnet.Status{Self: mach("nA", "alpha", "127.0.0.2")}, nil)
	a := start(t, fake, freePort(t), dir)
	if list := a.machines(); len(list) != 1 || list[0].ID != "nA" {
		t.Fatalf("machines = %+v", list)
	}
}
