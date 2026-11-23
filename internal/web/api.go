// Package web serves the REST admin API and the haunted dashboard.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"sort"
	"strings"
	"time"

	"necro-gateway/internal/app"
	"necro-gateway/internal/discovery/xmlrpc"
	"necro-gateway/internal/domain"
	"necro-gateway/internal/mcpserver"
	"necro-gateway/internal/registry"
)

//go:embed views/*.html static/*
var assets embed.FS

// Server is the web surface.
type Server struct {
	G    *app.Gateway
	tmpl *template.Template
}

// New creates the web server.
func New(g *app.Gateway) *Server {
	funcs := template.FuncMap{
		"pretty": func(raw json.RawMessage) string {
			var v any
			if json.Unmarshal(raw, &v) != nil {
				return string(raw)
			}
			b, _ := json.MarshalIndent(v, "", "  ")
			return string(b)
		},
		"json": func(v any) template.JS { b, _ := json.Marshal(v); return template.JS(b) },
	}
	t := template.Must(template.New("").Funcs(funcs).ParseFS(assets, "views/*.html"))
	return &Server{G: g, tmpl: t}
}

// serviceView is the public representation of a service (no secrets).
type serviceView struct {
	ID           string          `json:"id"`
	Slug         string          `json:"slug"`
	Name         string          `json:"name"`
	Protocol     domain.Protocol `json:"protocol"`
	SourceURL    string          `json:"sourceUrl"`
	WSDLURL      string          `json:"wsdlUrl,omitempty"`
	Endpoint     string          `json:"endpoint"`
	ReadOnly     bool            `json:"readOnly"`
	HasAuth      bool            `json:"hasAuth"`
	Status       string          `json:"status"`
	Era          string          `json:"era"`
	DiscoveredAt time.Time       `json:"discoveredAt"`
	ToolCount    int             `json:"toolCount"`
}

func view(s *domain.Service) serviceView {
	return serviceView{ID: s.ID, Slug: s.Slug, Name: s.Name, Protocol: s.Protocol, SourceURL: s.SourceURL, WSDLURL: s.WSDLURL,
		Endpoint: s.Endpoint, ReadOnly: s.ReadOnly, HasAuth: s.Auth != nil, Status: s.Status, Era: s.Era,
		DiscoveredAt: s.DiscoveredAt, ToolCount: len(s.Tools)}
}

type toolView struct {
	Name         string                 `json:"name"`
	Service      string                 `json:"service"`
	Title        string                 `json:"title"`
	Description  string                 `json:"description"`
	InputSchema  json.RawMessage        `json:"inputSchema"`
	OutputSchema json.RawMessage        `json:"outputSchema,omitempty"`
	Annotations  domain.ToolAnnotations `json:"annotations"`
	Source       string                 `json:"source"`
	Enabled      bool                   `json:"enabled"`
	Binding      domain.Binding         `json:"binding"`
}

func tview(t *domain.Tool) toolView {
	return toolView{t.Name, t.ServiceSlug, t.Title, t.Description, t.InputSchema, t.OutputSchema, t.Annotations, t.Source, t.Enabled, t.Binding}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

// guard requires the bearer token for mutating requests when keys are configured.
func (s *Server) guard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !mcpserver.Authorized(s.G, r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="necro-gateway"`)
			writeError(w, http.StatusUnauthorized, "missing or invalid bearer token")
			return
		}
		h(w, r)
	}
}

// Mount registers every route.
func (s *Server) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]any{"ok": true}) })
	mux.HandleFunc("GET /metrics", s.metrics)

	mux.HandleFunc("POST /api/services", s.guard(s.createService))
	mux.HandleFunc("GET /api/services", s.listServices)
	mux.HandleFunc("GET /api/services/{slug}", s.getService)
	mux.HandleFunc("POST /api/services/{slug}/rediscover", s.guard(s.rediscover))
	mux.HandleFunc("DELETE /api/services/{slug}", s.guard(s.deleteService))
	mux.HandleFunc("GET /api/services/{slug}/tools", s.listTools)
	mux.HandleFunc("GET /api/services/{slug}/discovery-log", s.discoveryLog)
	mux.HandleFunc("PATCH /api/tools/{name}", s.guard(s.patchTool))
	mux.HandleFunc("POST /api/tools/{name}/test", s.guard(s.testTool))
	mux.HandleFunc("POST /api/manifests", s.guard(s.manifest))
	mux.HandleFunc("GET /api/audit", s.guard(s.audit))

	sub, _ := fs.Sub(assets, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(sub))))
	mux.HandleFunc("GET /{$}", s.pageHome)
	mux.HandleFunc("GET /services/{slug}", s.pageService)
	mux.HandleFunc("GET /connect", s.pageConnect)
}

func (s *Server) createService(w http.ResponseWriter, r *http.Request) {
	var req app.RegisterRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
		writeError(w, 400, "invalid JSON body")
		return
	}
	if req.URL == "" && req.Manifest == "" {
		writeError(w, 400, "url is required")
		return
	}
	svc, err := s.G.RegisterAsync(req)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": svc.ID, "slug": svc.Slug, "status": svc.Status})
}

func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, 400, "read error")
		return
	}
	m, err := xmlrpc.ParseManifest(b)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	svc, err := s.G.RegisterAsync(app.RegisterRequest{URL: m.Endpoint, Name: m.Service, Manifest: string(b)})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": svc.ID, "slug": svc.Slug})
}

func (s *Server) listServices(w http.ResponseWriter, _ *http.Request) {
	out := []serviceView{}
	for _, svc := range s.G.Reg.Services() {
		out = append(out, view(svc))
	}
	writeJSON(w, 200, out)
}

func (s *Server) getService(w http.ResponseWriter, r *http.Request) {
	svc, err := s.G.Reg.Service(r.PathValue("slug"))
	if err != nil {
		writeError(w, 404, "no such service")
		return
	}
	writeJSON(w, 200, map[string]any{"service": view(svc), "log": svc.Log})
}

func (s *Server) rediscover(w http.ResponseWriter, r *http.Request) {
	svc, err := s.G.Reg.Service(r.PathValue("slug"))
	if err != nil {
		writeError(w, 404, "no such service")
		return
	}
	n, err := s.G.RegisterAsync(app.RegisterRequest{URL: svc.SourceURL, Name: svc.Name, Auth: svc.Auth, ReadOnly: svc.ReadOnly})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"slug": n.Slug})
}

func (s *Server) deleteService(w http.ResponseWriter, r *http.Request) {
	if err := s.G.Reg.Delete(r.PathValue("slug")); err != nil {
		writeError(w, 404, "no such service")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listTools(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, err := s.G.Reg.Service(slug); err != nil {
		writeError(w, 404, "no such service")
		return
	}
	out := []toolView{}
	for _, t := range s.G.Reg.Tools(slug, true) {
		out = append(out, tview(t))
	}
	writeJSON(w, 200, out)
}

func (s *Server) patchTool(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Enabled     *bool                   `json:"enabled"`
		Description *string                 `json:"description"`
		Annotations *domain.ToolAnnotations `json:"annotations"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeError(w, 400, "invalid JSON body")
		return
	}
	err := s.G.Reg.UpdateTool(r.PathValue("name"), func(t *domain.Tool) {
		if p.Enabled != nil {
			t.Enabled = *p.Enabled
		}
		if p.Description != nil {
			t.Description = domain.SanitizeText(*p.Description, 500)
		}
		if p.Annotations != nil {
			t.Annotations = *p.Annotations
		}
	})
	if errors.Is(err, registry.ErrNotFound) {
		writeError(w, 404, "no such tool")
		return
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	_ = s.G.Reg.Save()
	t, _, _ := s.G.Reg.Tool(r.PathValue("name"))
	writeJSON(w, 200, tview(t))
}

func (s *Server) testTool(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&p); err != nil {
		writeError(w, 400, "invalid JSON body")
		return
	}
	res := s.G.Call(r.Context(), "ui", r.PathValue("name"), p.Arguments)
	writeJSON(w, 200, res)
}

func (s *Server) audit(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, s.G.Audit(100)) }

// discoveryLog streams a service's discovery log over SSE until it settles.
func (s *Server) discoveryLog(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	sent := 0
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(90 * time.Second)
	for {
		svc, err := s.G.Reg.Service(slug)
		if err != nil {
			fmt.Fprint(w, "event: done\ndata: {\"status\":\"gone\"}\n\n")
			fl.Flush()
			return
		}
		for ; sent < len(svc.Log); sent++ {
			b, _ := json.Marshal(svc.Log[sent])
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		if svc.Status != "discovering" {
			b, _ := json.Marshal(map[string]any{"status": svc.Status, "tools": len(svc.Tools)})
			fmt.Fprintf(w, "event: done\ndata: %s\n\n", b)
			fl.Flush()
			return
		}
		fl.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-deadline:
			return
		case <-tick.C:
		}
	}
}

func (s *Server) metrics(w http.ResponseWriter, _ *http.Request) {
	svcs := s.G.Reg.Services()
	tools := 0
	status := map[string]int{}
	for _, v := range svcs {
		tools += len(v.Tools)
		status[v.Status]++
	}
	calls := map[string]int{}
	for _, a := range s.G.Audit(500) {
		calls[a.Status]++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# TYPE necro_services gauge\nnecro_services %d\n# TYPE necro_tools gauge\nnecro_tools %d\n", len(svcs), tools)
	keys := func(m map[string]int) []string {
		var k []string
		for x := range m {
			k = append(k, x)
		}
		sort.Strings(k)
		return k
	}
	for _, k := range keys(status) {
		fmt.Fprintf(&b, "necro_services_by_status{status=%q} %d\n", k, status[k])
	}
	for _, k := range keys(calls) {
		fmt.Fprintf(&b, "necro_calls_recent{status=%q} %d\n", k, calls[k])
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	_, _ = w.Write([]byte(b.String()))
}

// ---------- pages ----------

type pageData struct {
	Title     string
	Services  []*domain.Service
	Service   *domain.Service
	Tools     []*domain.Tool
	PublicURL string
	NeedsKey  bool
}

func (s *Server) render(w http.ResponseWriter, name string, d pageData) {
	d.PublicURL = strings.TrimRight(s.G.Cfg.PublicURL, "/")
	d.NeedsKey = len(s.G.Cfg.APIKeys) > 0
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, name, d); err != nil {
		http.Error(w, "template error", 500)
	}
}

func (s *Server) pageHome(w http.ResponseWriter, _ *http.Request) {
	s.render(w, "home.html", pageData{Title: "The Graveyard", Services: s.G.Reg.Services()})
}

func (s *Server) pageService(w http.ResponseWriter, r *http.Request) {
	svc, err := s.G.Reg.Service(r.PathValue("slug"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, "service.html", pageData{Title: svc.Name, Service: svc, Tools: s.G.Reg.Tools(svc.Slug, true)})
}

func (s *Server) pageConnect(w http.ResponseWriter, _ *http.Request) {
	s.render(w, "connect.html", pageData{Title: "Connect", Services: s.G.Reg.Services()})
}

var _ = context.Background
