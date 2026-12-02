package llmapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// A wire whose offer names apiRoot may serve more models than the one it publishes:
// LM Studio lists every downloaded model at its root. The node lists them, and before a
// request for one that is not loaded it unloads the model it loaded itself last on that
// LM Studio, then loads the new one. A model loaded by anyone else is never unloaded.
const (
	catalogTTL      = 10 * time.Second
	catalogTimeout  = 15 * time.Second // the root may be a peer's LM Studio through Cloudflare
	maxCatalogBytes = 4 << 20
	loadTimeout     = 10 * time.Minute // a large model from a slow disk
	loadedFile      = "llm-api-loaded.json"
	loadedAtFile    = "llm-api-loaded-at.json"
)

var (
	catalogClient = &http.Client{Transport: proxyTransport, Timeout: catalogTimeout}
	loadClient    = &http.Client{Transport: proxyTransport} // a load ends with the request
)

// lmModel is one downloaded chat model; loaded holds its instance IDs.
type lmModel struct {
	id     string
	loaded []string
}

// lmCatalog is what a root lists. rest is true for LM Studio's REST v1 (0.4+), which can
// also load and unload; the older v0 list only names the models.
type lmCatalog struct {
	models []lmModel
	rest   bool
}

func (c lmCatalog) find(id string) (lmModel, bool) {
	for _, mo := range c.models {
		if mo.id == id || slices.Contains(mo.loaded, id) {
			return mo, true
		}
	}
	return lmModel{}, false
}

func (c lmCatalog) hasInstance(id string) bool {
	for _, mo := range c.models {
		if slices.Contains(mo.loaded, id) {
			return true
		}
	}
	return false
}

func rootURL(root *url.URL, p string) string { return strings.TrimSuffix(root.String(), "/") + p }

// fetchCatalog lists the chat models (llm, vlm) under root, never embeddings.
func fetchCatalog(ctx context.Context, root *url.URL) (lmCatalog, error) {
	var v1 struct {
		Models *[]struct {
			Key, Type       string
			LoadedInstances []struct{ ID string } `json:"loaded_instances"`
		} `json:"models"`
	}
	err1 := getJSON(ctx, rootURL(root, "/api/v1/models"), &v1)
	if err1 == nil && v1.Models != nil {
		c := lmCatalog{rest: true}
		for _, mo := range *v1.Models {
			if mo.Key != "" && isChatModel(mo.Type) {
				lm := lmModel{id: mo.Key}
				for _, in := range mo.LoadedInstances {
					lm.loaded = append(lm.loaded, in.ID)
				}
				c.models = append(c.models, lm)
			}
		}
		return c, nil
	}
	var v0 struct {
		Data *[]struct{ ID, Type, State string } `json:"data"`
	}
	err0 := getJSON(ctx, rootURL(root, "/api/v0/models"), &v0)
	if err0 == nil && v0.Data != nil {
		c := lmCatalog{}
		for _, mo := range *v0.Data {
			if mo.ID != "" && isChatModel(mo.Type) {
				lm := lmModel{id: mo.ID}
				if mo.State == "loaded" {
					lm.loaded = []string{mo.ID}
				}
				c.models = append(c.models, lm)
			}
		}
		return c, nil
	}
	return lmCatalog{}, errors.Join(err1, err0, errors.New("no model list at this root"))
}

func isChatModel(typ string) bool { return typ == "llm" || typ == "vlm" }

func getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	res, err := catalogClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: status %d", req.URL.Path, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, maxCatalogBytes)).Decode(v)
}

// postJSON sends body to root+p and decodes a JSON answer into out (when non-nil).
func postJSON(ctx context.Context, root *url.URL, p string, body, out any) error {
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rootURL(root, p), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := loadClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxCatalogBytes))
	if res.StatusCode != http.StatusOK {
		var e struct{ Error struct{ Message string } }
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			return errors.New(e.Error.Message)
		}
		return fmt.Errorf("status %d", res.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// refreshCatalogs fetches the stale catalogs of a node's online wires, outside m.mu.
func (m *Manager) refreshCatalogs(ctx context.Context, nodeID string) {
	type job struct {
		wb   *wiredBackend
		root *url.URL
	}
	var jobs []job
	now := time.Now()
	m.mu.Lock()
	if inst := m.instances[nodeID]; inst != nil {
		for _, ref := range inst.order {
			wb := inst.wires[ref]
			if !wb.online || now.Sub(wb.catalogAt) < catalogTTL {
				continue
			}
			if u := validAPIBase(wb.apiRoot, ref.Machine != m.self, m.tunnelPort); wb.apiRoot != "" && u != nil {
				wb.catalogAt = now // one fetch at a time; a failure is retried after catalogTTL
				jobs = append(jobs, job{wb, u})
			}
		}
	}
	m.mu.Unlock()
	for _, j := range jobs {
		m.fetchInto(ctx, nodeID, j.wb, j.root)
	}
}

// fetchInto fetches root's catalog for wire wb of nodeID and keeps it there.
func (m *Manager) fetchInto(ctx context.Context, nodeID string, wb *wiredBackend, root *url.URL) (lmCatalog, error) {
	m.mu.Lock()
	wctx, apiRoot := wb.ctx, wb.apiRoot
	m.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(wctx, cancel)()
	c, err := fetchCatalog(ctx, root)
	if err != nil {
		slog.Debug("llm-api model list unavailable", "backend", root.Host, "err", err)
	}
	m.mu.Lock()
	if inst := m.instances[nodeID]; inst != nil && inst.wires[wb.ref] == wb && wb.apiRoot == apiRoot {
		if err == nil {
			wb.catalog = c
		}
		wb.catalogAt = time.Now() // a failure keeps the last list and is retried after catalogTTL
	}
	m.mu.Unlock()
	return c, err
}

// catalogEntry is one listed model a wire serves besides its own.
type catalogEntry struct {
	id string
	wb *wiredBackend
}

// catalogModels names the catalog models of online wires that no wire or earlier entry
// already uses, in wire order. The caller holds m.mu.
func (inst *instance) catalogModels() []catalogEntry {
	taken := map[string]bool{defaultAlias: true}
	for _, ref := range inst.order {
		taken[inst.wires[ref].exposedID] = true
	}
	var out []catalogEntry
	for _, ref := range inst.order {
		wb := inst.wires[ref]
		if !wb.online {
			continue
		}
		for _, mo := range wb.catalog.models {
			if !taken[mo.id] {
				taken[mo.id] = true
				out = append(out, catalogEntry{mo.id, wb})
			}
		}
	}
	return out
}

// engineLock serializes loads on one LM Studio (one engine node); it waits for ctx.
func (m *Manager) engineLock(ctx context.Context, engine string) (func(), error) {
	m.mu.Lock()
	sem := m.loadLocks[engine]
	if sem == nil {
		sem = make(chan struct{}, 1)
		m.loadLocks[engine] = sem
	}
	m.mu.Unlock()
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ensureLoaded makes be's model loaded on its LM Studio before the request goes out. A
// model already loaded, by anyone, is used as it is. Otherwise the model this node's
// manager loaded there last is unloaded first, so AgentTree keeps at most one model
// loaded per LM Studio. Without REST v1 it does nothing and LM Studio's just-in-time
// loading, if on, loads the model. On success the request counts as in progress on its
// model until it calls the returned func, and that model is never unloaded meanwhile:
// a switch waits for it, up to busyTimeout, and then fails with errModelBusy.
func (m *Manager) ensureLoaded(ctx context.Context, nodeID string, be backend) (func(), error) {
	if be.root == nil || be.upstreamModel == "" {
		return m.use(be), nil
	}
	m.mu.Lock()
	fresh, rest := time.Since(be.wb.catalogAt) < catalogTTL, be.wb.catalog.rest
	mo, known := be.wb.catalog.find(be.upstreamModel)
	if fresh && (!rest || known && len(mo.loaded) > 0) && !m.unloading[be.engine] {
		defer m.mu.Unlock()
		return m.useLocked(be.engine, be.upstreamModel), nil
	}
	m.mu.Unlock()
	// The wait for a busy model happens without the engine lock, so requests for the
	// model still loaded keep flowing; each try lists the models again under the lock.
	busy := time.NewTimer(busyTimeout)
	defer busy.Stop()
	for {
		unlock, err := m.engineLock(ctx, be.engine)
		if err != nil {
			return nil, err
		}
		idle, err := m.loadLocked(ctx, nodeID, be)
		if err == nil && idle == nil {
			done := m.use(be) // counted under the lock, so no switch on this engine misses it
			unlock()
			return done, nil
		}
		unlock()
		if err != nil {
			return nil, err
		}
		select {
		case <-idle:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-busy.C:
			return nil, errModelBusy
		}
	}
}

// loadLocked is ensureLoaded's work under the engine lock. A non-nil channel means the
// model it must unload is still in use: nothing was done, and the channel closes when a
// request ends.
func (m *Manager) loadLocked(ctx context.Context, nodeID string, be backend) (<-chan struct{}, error) {
	c, err := m.fetchInto(ctx, nodeID, be.wb, be.root)
	if err != nil || !c.rest {
		return nil, nil // no REST API to manage loads with: forward as before
	}
	mo, known := c.find(be.upstreamModel)
	if known && len(mo.loaded) > 0 {
		return nil, nil
	}
	if !known {
		return nil, nil // not a downloaded chat model; let LM Studio answer
	}
	if own := m.loaded.get(be.engine); own != "" && c.hasInstance(own) {
		if idle := m.claimIdle(be.engine, c, own); idle != nil {
			return idle, nil
		}
		defer func() {
			m.mu.Lock()
			delete(m.unloading, be.engine)
			m.mu.Unlock()
		}()
	}
	return nil, m.switchLocked(ctx, be, c, mo)
}

// switchLocked unloads the model AgentTree loaded on be's engine, if any, and loads mo.
func (m *Manager) switchLocked(ctx context.Context, be backend, c lmCatalog, mo lmModel) error {
	// A client that gives up must not abort a load another retry would start over.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
	defer cancel()
	defer context.AfterFunc(be.ctx, cancel)()
	if own := m.loaded.get(be.engine); own != "" && c.hasInstance(own) {
		slog.Info("llm-api unloading the model it loaded", "engine", be.engine, "model", own)
		if err := postJSON(ctx, be.root, "/api/v1/models/unload", map[string]string{"instance_id": own}, nil); err != nil {
			return fmt.Errorf("Could not unload %s, which AgentTree loaded before: %w", own, err)
		}
	}
	// Recorded before loading: a load that fails or is cut off may still finish in LM Studio.
	// REST loads are named by their model key.
	m.mu.Lock()
	at := loadRecord{Root: be.wb.apiRoot}
	if be.upstreamModel == be.wb.upstreamModel {
		at.Model = be.upstreamModel // the engine's own model: a switch away from it frees it
	}
	m.mu.Unlock()
	if err := m.setLoadRecord(be.engine, at); err != nil {
		return fmt.Errorf("Could not record the model to load: %w", err)
	}
	if err := m.loaded.set(be.engine, mo.id); err != nil {
		return fmt.Errorf("Could not record the model to load: %w", err)
	}
	load := map[string]any{"model": mo.id}
	if be.contextLength > 0 { // LM Studio caps it at the model's maximum
		load["context_length"] = be.contextLength
	}
	slog.Info("llm-api loading a model", "engine", be.engine, "model", mo.id)
	var res struct {
		InstanceID string `json:"instance_id"`
	}
	if err := postJSON(ctx, be.root, "/api/v1/models/load", load, &res); err != nil {
		return fmt.Errorf("Could not load %s: %w", mo.id, err)
	}
	if res.InstanceID != "" && res.InstanceID != mo.id {
		if err := m.loaded.set(be.engine, res.InstanceID); err != nil {
			slog.Warn("llm-api could not record the model it loaded", "err", err)
		}
	}
	m.mu.Lock()
	be.wb.catalogAt = time.Time{} // the next request lists it as loaded
	m.mu.Unlock()
	return nil
}
