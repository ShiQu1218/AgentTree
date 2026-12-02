package llmapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/tunnel"
)

const (
	maxJSONBody = 16 << 20 // largest JSON request body read into memory
	bodySlots   = 16       // JSON bodies buffered at once across all nodes
	dialTimeout = 30 * time.Second
	// gatewayStatus replaces 502 and 504 in this node's own answers: Cloudflare swaps the body
	// of an origin 502/504 for "error code: 502", so clients behind it would never see the JSON.
	gatewayStatus = http.StatusServiceUnavailable
)

// proxyTransport only reaches loopback and never a system proxy (R3). LLM prefill may
// take minutes before the first header.
var proxyTransport = &http.Transport{
	Proxy:                 nil,
	DialContext:           dialLoopback,
	ResponseHeaderTimeout: 10 * time.Minute,
	IdleConnTimeout:       time.Minute,
}

var bodySem = make(chan struct{}, bodySlots)

// postRoutes are the forwarded OpenAI endpoints; true marks those that take multipart uploads.
var postRoutes = map[string]bool{
	"/v1/chat/completions":     false,
	"/v1/completions":          false,
	"/v1/embeddings":           false,
	"/v1/responses":            false,
	"/v1/audio/transcriptions": true,
	"/v1/audio/translations":   true,
}

// Request headers that belong to this listener, never to the LLM.
var strippedOut = []string{"Authorization", "Cookie", "Origin", "Sec-Fetch-Site", "Proxy-Authorization"}

// Response headers this proxy sets itself or never passes on.
var strippedIn = []string{"Set-Cookie", "Cache-Control", "X-Content-Type-Options", "X-Accel-Buffering"}

func dialLoopback(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var d net.Dialer
	switch host {
	case "127.0.0.1", "::1":
		return d.DialContext(ctx, network, address)
	case "localhost": // pinned so DNS cannot point it elsewhere
		if conn, err := d.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port)); err == nil {
			return conn, nil
		}
		return d.DialContext(ctx, network, net.JoinHostPort("::1", port))
	}
	return nil, fmt.Errorf("llmapi: %s is not a loopback address", host)
}

// validAPIBase accepts what a tunnel can deliver (an LLM on loopback, or this daemon's /t/
// consumer route) but never the daemon's own control API. A remote wire's offer arrives as
// the peer wrote it, so it may only name a /t/<id> consumer route (R5), and when tunnelPort
// is set only the one on that port, which is where this daemon serves /t/ (R6).
func validAPIBase(raw string, remote bool, tunnelPort int) *url.URL {
	u := tunnel.LocalURL(raw)
	if u == nil || strings.HasPrefix(path.Clean("/"+u.Path)+"/", "/api/v1/local/") {
		return nil
	}
	if remote {
		parts := strings.SplitN(u.Path, "/", 4) // "", "t", <id>, rest
		if len(parts) < 3 || parts[0] != "" || parts[1] != "t" || !isTunnelID(parts[2]) {
			return nil
		}
		if tunnelPort != 0 && u.Port() != strconv.Itoa(tunnelPort) {
			return nil
		}
	}
	return u
}

// isTunnelID matches tunnel consumer IDs: 32 lowercase hex digits.
func isTunnelID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// isIdentityHeader names who the client is (set by cloudflared, tailscale serve or other
// proxies); it never leaves this machine.
func isIdentityHeader(canonical string) bool {
	switch canonical {
	case "Forwarded", "X-Real-Ip":
		return true
	}
	return strings.HasPrefix(canonical, "Tailscale-") || strings.HasPrefix(canonical, "Cf-") || strings.HasPrefix(canonical, "X-Forwarded-")
}

// normalizeResponse keeps what clients parse well-formed: an error page that is not JSON
// (such as Cloudflare's HTML 502 or 524 page for a hop that timed out) becomes an
// OpenAI-style error, and an event stream is labelled UTF-8. Other bodies pass through untouched.
func normalizeResponse(res *http.Response) {
	mediaType, params, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if mediaType == "text/event-stream" && params["charset"] == "" {
		res.Header.Set("Content-Type", "text/event-stream; charset=utf-8")
	}
	gateway := res.StatusCode == http.StatusBadGateway || res.StatusCode == http.StatusGatewayTimeout || res.StatusCode == 524
	status := res.StatusCode
	if gateway { // also for a JSON body, which Cloudflare would replace on a 502/504
		res.StatusCode, res.Status = gatewayStatus, http.StatusText(gatewayStatus)
	}
	if status < 400 || mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") {
		return
	}
	_ = res.Body.Close()
	msg := fmt.Sprintf("The LLM backend answered HTTP %d without a JSON body.", status)
	if gateway {
		msg += " A hop on the way may have timed out: Cloudflare ends a request that sends nothing for about 100 seconds, so send \"stream\": true for long completions."
	}
	data, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg, "type": "upstream_error", "code": "upstream_error"}})
	data = append(data, '\n')
	for _, k := range []string{"Content-Encoding", "Content-Length", "Content-Disposition", "Etag", "Last-Modified", "Content-Security-Policy"} {
		res.Header.Del(k)
	}
	res.Header.Set("Content-Type", "application/json")
	res.Header.Set("Content-Length", strconv.Itoa(len(data)))
	res.Body = io.NopCloser(bytes.NewReader(data))
	res.ContentLength = int64(len(data))
	res.TransferEncoding = nil
}

// writeError writes an OpenAI-style error body.
func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": message, "type": code, "code": code}})
}

// handler serves one node's OpenAI-compatible API.
func (m *Manager) handler(nodeID string) http.Handler {
	limiter := newAuthLimiter(time.Now)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.serve(w, r, nodeID, limiter)
	})
}

func (m *Manager) serve(w http.ResponseWriter, r *http.Request, nodeID string, limiter *authLimiter) {
	if ok, hint := hostAllowed(r, m.hostPolicy(nodeID)); !ok {
		writeError(w, http.StatusForbidden, "host_not_allowed", hint)
		return
	}
	m.mu.Lock()
	inst := m.instances[nodeID]
	var cfg config
	if inst != nil {
		cfg = inst.cfg
	}
	m.mu.Unlock()
	if inst == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "This LLM API node is not running.")
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	if cfg.allowCors {
		h.Set("Access-Control-Allow-Origin", "*")
	}
	if r.URL.IsAbs() || r.URL.Host != "" || !tunnel.SafePath(r.URL.Path) || !tunnel.SafePath(r.URL.EscapedPath()) {
		writeError(w, http.StatusBadRequest, "invalid_path", "The request path is not valid.")
		return
	}
	if r.Method == http.MethodOptions { // never charged to the wrong-key limiter
		if cfg.allowCors {
			preflight(w, r)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	client := clientKey(r)
	if limiter.blocked(client) {
		h.Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "rate_limit_exceeded", "Too many requests with a wrong API key. Try again in a minute.")
		return
	}
	keyCtx, ok := m.authorize(nodeID, bearer(r))
	if !ok {
		limiter.fail(client)
		writeError(w, http.StatusUnauthorized, "invalid_api_key", "Missing or wrong API key. Send it as: Authorization: Bearer <key>.")
		return
	}
	p := r.URL.Path
	if p == "/v1/models" || strings.HasPrefix(p, "/v1/models/") {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodNotAllowed(w, "GET, HEAD")
			return
		}
		m.refreshCatalogs(r.Context(), nodeID)
		m.models(w, nodeID, strings.TrimPrefix(p, "/v1/models"))
		return
	}
	multipartOK, known := postRoutes[p]
	switch {
	case !known:
		writeError(w, http.StatusNotFound, "not_found", "Unknown endpoint "+p+".")
	case r.Method != http.MethodPost:
		methodNotAllowed(w, "POST")
	default:
		m.forward(w, r, nodeID, keyCtx, multipartOK)
	}
}

func preflight(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, OPTIONS")
	allow := r.Header.Get("Access-Control-Request-Headers")
	if allow == "" {
		allow = "Authorization, Content-Type"
	}
	h.Set("Access-Control-Allow-Headers", allow)
	h.Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use "+allow+" on this endpoint.")
}

func bearer(r *http.Request) string {
	v := r.Header.Get("Authorization")
	if len(v) > 7 && strings.EqualFold(v[:7], "Bearer ") {
		return strings.TrimSpace(v[7:])
	}
	return ""
}

// authorize checks the key under m.mu, where Regenerate rotates key and keyCtx together.
func (m *Manager) authorize(nodeID, token string) (context.Context, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst := m.instances[nodeID]
	if inst == nil || !m.keys.Verify(nodeID, token) {
		return nil, false
	}
	return inst.keyCtx, true
}

type modelObject struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

// models answers /v1/models (id "") and /v1/models/<id> from the wired, online backends.
func (m *Manager) models(w http.ResponseWriter, nodeID, id string) {
	list := []modelObject{}
	m.mu.Lock()
	if inst := m.instances[nodeID]; inst != nil {
		if inst.defaultWire() != nil {
			list = append(list, modelObject{ID: defaultAlias, Object: "model", OwnedBy: "agenttree"})
		}
		for _, ref := range inst.order {
			if wb := inst.wires[ref]; wb.online {
				list = append(list, modelObject{ID: wb.exposedID, Object: "model", OwnedBy: ref.Machine + "/" + ref.Node})
			}
		}
		for _, e := range inst.catalogModels() {
			list = append(list, modelObject{ID: e.id, Object: "model", OwnedBy: e.wb.ref.Machine + "/" + e.wb.ref.Node})
		}
	}
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if id == "" {
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": list})
		return
	}
	id = strings.TrimPrefix(id, "/")
	for _, mo := range list {
		if mo.ID == id {
			_ = json.NewEncoder(w).Encode(mo)
			return
		}
	}
	writeError(w, http.StatusNotFound, "model_not_found", "No model "+id+" is wired to this node.")
}

// backend is what one request is sent to, copied out from under m.mu.
type backend struct {
	ctx           context.Context
	target        *url.URL
	upstreamModel string
	wb            *wiredBackend // read its catalog fields only under m.mu
	root          *url.URL      // the wire's apiRoot; nil when it has none
	engine        string        // "<machine>/<node>" of the wire's source
	contextLength int
}

// pick resolves a client's model name; "default" or empty means the node's default.
func (m *Manager) pick(nodeID, model string) (backend, int, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst := m.instances[nodeID]
	if inst == nil {
		return backend{}, http.StatusServiceUnavailable, "This LLM API node is not running."
	}
	var wb *wiredBackend
	upstream := ""
	if model == "" || model == defaultAlias {
		if wb = inst.defaultWire(); wb == nil {
			return backend{}, http.StatusServiceUnavailable, "No default model is online. Wire an LLM, or check the Default model setting."
		}
	} else {
		for _, ref := range inst.order {
			if inst.wires[ref].exposedID == model {
				wb = inst.wires[ref]
			}
		}
		if wb == nil {
			for _, e := range inst.catalogModels() {
				if e.id == model {
					wb, upstream = e.wb, model
				}
			}
		}
		if wb == nil {
			return backend{}, http.StatusNotFound, "No model " + model + " is wired to this node. GET /v1/models lists them."
		}
		if !wb.online {
			return backend{}, http.StatusServiceUnavailable, "Model " + model + " is offline."
		}
	}
	target := validAPIBase(wb.apiBase, wb.ref.Machine != m.self, m.tunnelPort)
	if target == nil {
		return backend{}, http.StatusBadGateway, "The backend address is not allowed."
	}
	if upstream == "" {
		upstream = wb.upstreamModel
	}
	var root *url.URL
	if wb.apiRoot != "" {
		root = validAPIBase(wb.apiRoot, wb.ref.Machine != m.self, m.tunnelPort)
	}
	return backend{ctx: wb.ctx, target: target, upstreamModel: upstream, wb: wb, root: root,
		engine: wb.ref.Machine + "/" + wb.ref.Node, contextLength: wb.contextLength}, 0, ""
}

// forward sends a POST to its backend. JSON bodies are read whole to route and rewrite
// "model"; multipart uploads stream to the default backend untouched.
func (m *Manager) forward(w http.ResponseWriter, r *http.Request, nodeID string, keyCtx context.Context, multipartOK bool) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var body []byte
	model := ""
	isMultipart := strings.HasPrefix(mediaType, "multipart/")
	switch {
	case !isMultipart:
		// Any non-multipart body is read as JSON, so `curl -d` works without -H.
		obj, status, msg := readJSON(w, r)
		if status != 0 {
			writeError(w, status, codeFor(status), msg)
			return
		}
		if raw, ok := obj["model"]; ok && json.Unmarshal(raw, &model) != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "model must be a string.")
			return
		}
		be, status, msg := m.pick(nodeID, model)
		if status == http.StatusNotFound { // maybe downloaded since the catalog was fetched
			m.refreshCatalogs(r.Context(), nodeID)
			be, status, msg = m.pick(nodeID, model)
		}
		if status != 0 {
			writeError(w, status, codeFor(status), msg)
			return
		}
		if be.upstreamModel != "" {
			obj["model"], _ = json.Marshal(be.upstreamModel)
		}
		var stream bool
		_ = json.Unmarshal(obj["stream"], &stream)
		body, _ = json.Marshal(obj)
		m.proxy(w, r, nodeID, be, keyCtx, body, stream)
	case multipartOK && mediaType == "multipart/form-data":
		be, status, msg := m.pick(nodeID, defaultAlias)
		if status != 0 {
			writeError(w, status, codeFor(status), msg)
			return
		}
		m.proxy(w, r, nodeID, be, keyCtx, nil, false)
	default:
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Send the request as application/json.")
	}
}

// readJSON reads a JSON object of at most maxJSONBody bytes; a non-zero status means it failed.
func readJSON(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, int, string) {
	select {
	case bodySem <- struct{}{}:
	case <-r.Context().Done():
		return nil, http.StatusServiceUnavailable, "The request was cancelled."
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxJSONBody))
	<-bodySem
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("The request body is larger than %d MiB.", maxJSONBody>>20)
	case err != nil:
		return nil, http.StatusBadRequest, "Could not read the request body."
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil || obj == nil {
		return nil, http.StatusBadRequest, "The request body must be a JSON object."
	}
	return obj, 0, ""
}

func codeFor(status int) string {
	switch status {
	case http.StatusNotFound:
		return "model_not_found"
	case http.StatusServiceUnavailable:
		return "model_unavailable"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusBadGateway:
		return "upstream_error"
	}
	return "invalid_request"
}

// proxy streams the request to be. It ends when the client leaves, the key is regenerated,
// or the wire goes away (unwired, offline, new apiBase). body replaces a JSON body when non-nil.
// The model is loaded first when it is not; stream keeps a streaming client's connection
// alive meanwhile and whenever the backend is silent.
func (m *Manager) proxy(w http.ResponseWriter, r *http.Request, nodeID string, be backend, keyCtx context.Context, body []byte, stream bool) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(keyCtx, cancel)()
	defer context.AfterFunc(be.ctx, cancel)()
	w.Header().Set("X-Accel-Buffering", "no")
	if stream {
		kw := newKeepAliveWriter(w)
		defer kw.finish()
		w = kw
	}
	done, err := m.ensureLoaded(ctx, nodeID, be)
	if err != nil {
		if ctx.Err() == nil {
			code := "model_unavailable"
			if errors.Is(err, errModelBusy) {
				code = "model_busy"
			}
			slog.Warn("llm-api could not load a model", "model", be.upstreamModel, "err", err)
			writeError(w, http.StatusServiceUnavailable, code, err.Error())
		}
		return
	}
	defer done()

	out := r.Clone(ctx)
	if body != nil {
		out.Body = io.NopCloser(bytes.NewReader(body))
		out.ContentLength = int64(len(body))
		out.TransferEncoding = nil
		out.Header.Del("Content-Length")
		out.Header.Del("Transfer-Encoding")
		out.Header.Set("Content-Type", "application/json")
	}
	basePath := strings.TrimSuffix(be.target.Path, "/")
	rp := &httputil.ReverseProxy{
		Transport:     proxyTransport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = be.target.Scheme, be.target.Host
			pr.Out.URL.Path = basePath + strings.TrimPrefix(pr.In.URL.Path, "/v1")
			pr.Out.URL.RawPath, pr.Out.URL.RawQuery = "", ""
			pr.Out.Host = be.target.Host
			for _, k := range strippedOut {
				pr.Out.Header.Del(k)
			}
			for k := range pr.Out.Header {
				if isIdentityHeader(k) {
					pr.Out.Header.Del(k)
				}
			}
		},
		ModifyResponse: func(res *http.Response) error {
			for k := range res.Header {
				if strings.HasPrefix(k, "Access-Control-") {
					res.Header.Del(k)
				}
			}
			for _, k := range strippedIn {
				res.Header.Del(k)
			}
			normalizeResponse(res)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if ctx.Err() != nil && r.Context().Err() == nil {
				writeError(w, http.StatusServiceUnavailable, "model_unavailable", "The model was disconnected or the API key changed.")
				return
			}
			slog.Warn("llm-api backend failed", "backend", be.target.Host, "err", err)
			writeError(w, gatewayStatus, "upstream_error", "The LLM backend did not answer.")
		},
	}
	rp.ServeHTTP(w, out)
}
