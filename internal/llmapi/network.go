package llmapi

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	accessTailnet    = "tailnet"
	accessLAN        = "lan"
	accessCloudflare = "cloudflare"
	accessLocal      = "local"

	tailscaleServePort = 8443
)

// normalizePublicURL checks the user's Public URL and returns it ending in /v1.
// An empty value means none is set.
func normalizePublicURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return "", fmt.Errorf("public URL is not a URL: %w", err)
	case u.Scheme != "http" && u.Scheme != "https":
		return "", errors.New("public URL must start with https:// or http://")
	case u.User != nil:
		return "", errors.New("public URL must not contain a user name or password")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "":
		return "", errors.New("public URL must not contain a query or fragment")
	case u.Hostname() == "":
		return "", errors.New("public URL has no host")
	}
	path := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(path, "/v1") {
		path += "/v1"
	}
	return (&url.URL{Scheme: u.Scheme, Host: strings.ToLower(u.Host), Path: path}).String(), nil
}

// publicHostname is the lowercase host name of a normalized public URL, or "".
func publicHostname(publicURL string) string {
	u, err := url.Parse(publicURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// defaultOutboundIPv4 returns the address the default route would use. Dialing UDP sends
// no packet; an offline host returns "".
func defaultOutboundIPv4() string {
	c, err := net.Dial("udp4", "1.1.1.1:80")
	if err != nil {
		return ""
	}
	defer c.Close()
	if a, ok := c.LocalAddr().(*net.UDPAddr); ok && a.IP.To4() != nil {
		return a.IP.String()
	}
	return ""
}

var (
	virtualSubstrings = []string{"vethernet", "wsl", "docker", "tailscale", "zerotier"}
	virtualPrefixes   = []string{"br-", "virbr", "vboxnet", "vmnet", "utun", "zt"}
)

// isVirtualInterface reports interfaces a phone on the LAN cannot reach: Hyper-V/WSL,
// container bridges, VM host-only networks and overlay VPNs.
func isVirtualInterface(name string) bool {
	name = strings.ToLower(name)
	for _, s := range virtualSubstrings {
		if strings.Contains(name, s) {
			return true
		}
	}
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

type nicAddr struct {
	name string
	ip   string
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// filterAndSortLANIPs keeps the private LAN IPv4s, ordered with the default-route address first.
// The default-route address is kept whatever its adapter is called: a Hyper-V external switch
// puts the physical NIC's address on a "vEthernet (...)" adapter.
func filterAndSortLANIPs(nics []nicAddr, defaultIP, excludeIP string) []string {
	var addrs []netip.Addr
	for _, n := range nics {
		a, err := netip.ParseAddr(n.ip)
		if err != nil || !a.Is4() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() || cgnat.Contains(a) {
			continue
		}
		if (isVirtualInterface(n.name) && n.ip != defaultIP) || n.ip == excludeIP || slices.Contains(addrs, a) {
			continue
		}
		addrs = append(addrs, a)
	}
	slices.SortFunc(addrs, func(x, y netip.Addr) int {
		switch {
		case x.String() == defaultIP:
			return -1
		case y.String() == defaultIP:
			return 1
		}
		return x.Compare(y)
	})
	out := make([]string, len(addrs))
	for i, a := range addrs {
		out[i] = a.String()
	}
	return out
}

// lanIPv4s lists this computer's reachable LAN addresses, best first.
func lanIPv4s(excludeIP string) []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var nics []nicAddr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				nics = append(nics, nicAddr{name: iface.Name, ip: ipn.IP.String()})
			}
		}
	}
	return filterAndSortLANIPs(nics, defaultOutboundIPv4(), excludeIP)
}

func apiURL(scheme, host string, port int) string {
	return scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/v1"
}

// buildEndpoints lists the URLs a client may use for this node, and picks the one to show first.
func buildEndpoints(c config, port int, tailnetIP, tailnetDNS string, lanIPs []string) ([]Endpoint, string) {
	local := apiURL("http", "127.0.0.1", port)
	eps := []Endpoint{{Mode: accessLocal, Kind: "local", Label: "This computer", URL: local}}
	primary := local
	tailnetEndpoints := func() {
		if tailnetIP != "" {
			eps = append(eps, Endpoint{Mode: accessTailnet, Kind: "tailnetIp", Label: "Tailnet address", URL: apiURL("http", tailnetIP, port)})
		}
		if tailnetDNS != "" {
			eps = append(eps, Endpoint{Mode: accessTailnet, Kind: "tailnetDns", Label: "Tailnet name", URL: apiURL("http", tailnetDNS, port)})
		}
	}
	switch c.access {
	case accessTailnet:
		tailnetEndpoints()
		if tailnetDNS != "" {
			eps = append(eps, Endpoint{Mode: accessTailnet, Kind: "tailscaleServe", Label: "Tailscale Serve HTTPS", URL: apiURL("https", tailnetDNS, tailscaleServePort), HTTPS: true})
			primary = apiURL("http", tailnetDNS, port)
		} else if tailnetIP != "" {
			primary = apiURL("http", tailnetIP, port)
		}
	case accessLAN:
		for _, ip := range lanIPs {
			eps = append(eps, Endpoint{Mode: accessLAN, Kind: "lan", Label: "Local network", URL: apiURL("http", ip, port)})
		}
		tailnetEndpoints()
		if len(lanIPs) > 0 {
			primary = apiURL("http", lanIPs[0], port)
		}
	}
	if c.publicURL != "" {
		eps = append(eps, Endpoint{Mode: "public", Kind: "public", Label: "Public URL", URL: c.publicURL, HTTPS: strings.HasPrefix(c.publicURL, "https://")})
		primary = c.publicURL
	}
	return eps, primary
}

// hostPolicy is what a listener accepts in the Host header (ruling R1).
type hostPolicy struct {
	access     string
	port       int
	tailnetIP  string
	tailnetDNS string
	publicHost string
}

// hostAllowed guards the listener against DNS rebinding: a page on another site can point its
// own name at this address, but the Host header still names that site. When the request is
// refused, hint says why in words the user can act on.
func hostAllowed(r *http.Request, p hostPolicy) (bool, string) {
	host, port, err := net.SplitHostPort(strings.ToLower(r.Host))
	if err != nil {
		host, port = strings.ToLower(r.Host), ""
	}
	host = strings.TrimSuffix(host, ".")
	onPort := port == strconv.Itoa(p.port)
	tailDNS := strings.TrimSuffix(strings.ToLower(p.tailnetDNS), ".")
	switch {
	case onPort && (host == "127.0.0.1" || host == "localhost"):
		return true, ""
	case p.publicHost != "" && host == p.publicHost:
		return true, ""
	}
	if p.access == accessTailnet || p.access == accessLAN {
		if (p.tailnetIP != "" && onPort && host == p.tailnetIP) || (tailDNS != "" && host == tailDNS) {
			return true, ""
		}
	}
	// A DNS rebinding attack needs a host name, so in lan mode any IP literal on our port is safe.
	if p.access == accessLAN && onPort && isIPLiteral(host) {
		return true, ""
	}
	if p.access == accessCloudflare && (strings.HasSuffix(host, ".trycloudflare.com") || r.Header.Get("Cf-Ray") != "") {
		return false, "Set Public URL on the LLM API node to https://" + host + " to accept requests through this Cloudflare tunnel."
	}
	return false, "This address is not accepted. Use one of the URLs shown on the LLM API node."
}

// isIPLiteral reports whether host (as net.SplitHostPort returns it) is an IP address.
func isIPLiteral(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil
}
