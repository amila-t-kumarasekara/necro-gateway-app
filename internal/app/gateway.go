// Package app wires discovery, policy, the registry and the invoker into the
// service layer shared by the MCP, A2A and REST surfaces.
package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"necro-gateway/internal/discovery"
	"necro-gateway/internal/domain"
	"necro-gateway/internal/invoke"
	"necro-gateway/internal/llm"
	"necro-gateway/internal/policy"
	"necro-gateway/internal/registry"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Config is the runtime configuration (see ConfigFromEnv).
type Config struct {
	DataPath       string
	SecretKey      string
	AllowPrivate   bool
	AllowHosts     []string
	OnlyAllowHosts []string
	RateLimit      int
	CallTimeout    time.Duration
	APIKeys        []string
	PublicURL      string
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ConfigFromEnv reads NECRO_* variables.
func ConfigFromEnv() Config {
	c := Config{
		DataPath:       envOr("NECRO_DATA", "necro-data.json"),
		SecretKey:      envOr("NECRO_SECRET_KEY", "necro-dev-secret-change-me"),
		AllowPrivate:   os.Getenv("NECRO_ALLOW_PRIVATE") == "true",
		AllowHosts:     splitList(os.Getenv("NECRO_ALLOW_HOSTS")),
		OnlyAllowHosts: splitList(os.Getenv("NECRO_ONLY_HOSTS")),
		APIKeys:        splitList(os.Getenv("NECRO_API_KEYS")),
		CallTimeout:    30 * time.Second,
		PublicURL:      envOr("NECRO_PUBLIC_URL", "http://localhost:8080"),
	}
	if v, err := strconv.Atoi(os.Getenv("NECRO_RATE_LIMIT")); err == nil {
		c.RateLimit = v
	}
	if v, err := time.ParseDuration(os.Getenv("NECRO_CALL_TIMEOUT")); err == nil {
		c.CallTimeout = v
	}
	return c
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// AuditEntry is one logged tool call.
type AuditEntry struct {
	At       time.Time `json:"at"`
	Tool     string    `json:"tool"`
	Caller   string    `json:"caller"`
	Status   string    `json:"status"` // ok | fault | error | denied
	Duration int64     `json:"durationMs"`
	Request  string    `json:"request,omitempty"`
	Response string    `json:"response,omitempty"`
}

// Gateway is the application service.
type Gateway struct {
	Cfg   Config
	Reg   *registry.Registry
	Guard *policy.Guard
	HTTP  *policy.HTTP
	Inv   *invoke.Invoker
	LLM   llm.Client

	mu     sync.Mutex
	audit  []AuditEntry
	valids map[string]*jsonschema.Schema
}

// New builds a gateway and loads persisted state.
func New(cfg Config) (*Gateway, error) {
	guard := &policy.Guard{AllowPrivate: cfg.AllowPrivate, AllowHosts: cfg.AllowHosts, OnlyAllowHosts: cfg.OnlyAllowHosts, RateLimit: cfg.RateLimit}
	h := guard.NewHTTP(cfg.CallTimeout)
	g := &Gateway{Cfg: cfg, Reg: registry.New(cfg.DataPath, cfg.SecretKey), Guard: guard, HTTP: h,
		Inv: invoke.New(h), LLM: llm.NewFromEnv(), valids: map[string]*jsonschema.Schema{}}
	if err := g.Reg.Load(); err != nil {
		return nil, err
	}
	return g, nil
}

// RegisterRequest is the input for registering a service.
type RegisterRequest struct {
	URL      string             `json:"url"`
	Name     string             `json:"name,omitempty"`
	DocsURL  string             `json:"docsUrl,omitempty"`
	DocsText string             `json:"docsText,omitempty"`
	Manifest string             `json:"manifest,omitempty"`
	Auth     *domain.AuthConfig `json:"auth,omitempty"`
	ReadOnly bool               `json:"readOnly,omitempty"`
}

func (g *Gateway) pickSlug(req RegisterRequest) string {
	base := req.Name
	if base == "" {
		if u, err := url.Parse(req.URL); err == nil {
			p := strings.Trim(u.Path, "/")
			if i := strings.LastIndexByte(p, '/'); i >= 0 {
				p = p[i+1:]
			}
			if i := strings.IndexByte(p, '.'); i > 0 {
				p = p[:i]
			}
			if p == "" || strings.EqualFold(p, "rpc2") {
				p = u.Hostname()
				if u.Port() != "" {
					p += "_" + u.Port()
				}
			}
			base = p
		}
	}
	slug := domain.Slugify(base)
	for i := 2; ; i++ {
		s, err := g.Reg.Service(slug)
		if err != nil || s.SourceURL == req.URL {
			return slug
		}
		slug = fmt.Sprintf("%s_%d", domain.Slugify(base), i)
	}
}

// RegisterAsync validates the request, stores a "discovering" placeholder and
// runs discovery in the background. Progress is visible in the service log.
func (g *Gateway) RegisterAsync(req RegisterRequest) (*domain.Service, error) {
	if err := g.Guard.CheckURL(req.URL); err != nil {
		return nil, err
	}
	slug := g.pickSlug(req)
	svc := &domain.Service{ID: newID(), Slug: slug, Name: firstNonEmpty(req.Name, slug), SourceURL: req.URL, Status: "discovering",
		ReadOnly: req.ReadOnly, Auth: req.Auth}
	if old, err := g.Reg.Service(slug); err == nil {
		svc.ID = old.ID
	}
	if err := g.Reg.Put(svc); err != nil {
		return nil, err
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, _ = g.runDiscovery(ctx, slug, req)
	}()
	return svc, nil
}

// Register discovers synchronously (used by the CLI and meta-tools).
func (g *Gateway) Register(ctx context.Context, req RegisterRequest) (*domain.Service, error) {
	if err := g.Guard.CheckURL(req.URL); err != nil {
		return nil, err
	}
	slug := g.pickSlug(req)
	svc := &domain.Service{ID: newID(), Slug: slug, Name: firstNonEmpty(req.Name, slug), SourceURL: req.URL, Status: "discovering",
		ReadOnly: req.ReadOnly, Auth: req.Auth}
	if err := g.Reg.Put(svc); err != nil {
		return nil, err
	}
	return g.runDiscovery(ctx, slug, req)
}

func (g *Gateway) logTo(slug string) func(level, f string, a ...any) {
	return func(level, f string, a ...any) {
		e := domain.LogEntry{At: time.Now(), Level: level, Message: fmt.Sprintf(f, a...)}
		g.Reg.Mutate(slug, func(s *domain.Service) { s.Log = append(s.Log, e) })
	}
}

func (g *Gateway) runDiscovery(ctx context.Context, slug string, req RegisterRequest) (*domain.Service, error) {
	logf := g.logTo(slug)
	logf("info", "summoning %s …", req.URL)
	out, err := discovery.Discover(ctx, g.HTTP, req.URL, discovery.Options{
		Slug: slug, Name: req.Name, DocsURL: req.DocsURL, DocsText: req.DocsText, Manifest: []byte(req.Manifest),
		Auth: req.Auth, LLM: g.LLM, Logf: logf,
	})
	if err != nil {
		logf("error", "%v", err)
		g.Reg.Mutate(slug, func(s *domain.Service) { s.Status = "error" })
		_ = g.Reg.Save()
		return nil, err
	}
	if err := g.Guard.CheckURL(out.Endpoint); err != nil {
		logf("error", "endpoint %s: %v", out.Endpoint, err)
		g.Reg.Mutate(slug, func(s *domain.Service) { s.Status = "error" })
		return nil, err
	}
	for _, w := range out.Warnings {
		logf("warn", "%s", w)
	}
	cur, _ := g.Reg.Service(slug)
	svc := &domain.Service{
		ID: cur.ID, Slug: slug, Name: firstNonEmpty(req.Name, out.Name, slug), Protocol: out.Protocol, SourceURL: req.URL,
		WSDLURL: out.WSDLURL, Endpoint: out.Endpoint, Auth: req.Auth, ReadOnly: req.ReadOnly, Status: "alive", Era: out.Era,
		DiscoveredAt: time.Now(), Log: cur.Log, Tools: out.Tools,
	}
	for _, t := range svc.Tools {
		t.ServiceSlug = slug
		if svc.ReadOnly && !t.Annotations.ReadOnlyHint {
			t.Enabled = true // stays listed; the policy guard denies calls
		}
	}
	svc.Log = append(svc.Log, domain.LogEntry{At: time.Now(), Level: "info",
		Message: fmt.Sprintf("%d tools raised from the dead.", len(svc.Tools))})
	if err := g.Reg.Put(svc); err != nil {
		return nil, err
	}
	return svc, nil
}

// Rediscover re-runs discovery for an existing service.
func (g *Gateway) Rediscover(ctx context.Context, slug string) (*domain.Service, error) {
	s, err := g.Reg.Service(slug)
	if err != nil {
		return nil, err
	}
	return g.Register(ctx, RegisterRequest{URL: s.SourceURL, Name: s.Name, Auth: s.Auth, ReadOnly: s.ReadOnly})
}

// CallResult is the outcome of a tool call.
type CallResult struct {
	Structured map[string]any `json:"structured,omitempty"`
	IsError    bool           `json:"isError"`
	Text       string         `json:"text"`
	Fault      *invoke.Fault  `json:"fault,omitempty"`
	Raw        invoke.Raw     `json:"raw"`
	Status     string         `json:"status"`
}

func (g *Gateway) validator(t *domain.Tool) *jsonschema.Schema {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := t.Name + "#" + strconv.Itoa(len(t.InputSchema))
	if s, ok := g.valids[key]; ok {
		return s
	}
	var s *jsonschema.Schema
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(t.InputSchema))
	if err == nil {
		c := jsonschema.NewCompiler()
		if c.AddResource("tool.json", doc) == nil {
			if sc, err := c.Compile("tool.json"); err == nil {
				s = sc
			}
		}
	}
	g.valids[key] = s // nil means "could not compile; skip validation"
	return s
}

var secretRE = regexp.MustCompile(`(?s)(<[A-Za-z0-9]*:?Password[^>]*>)[^<]*(</)`)

func redact(s string) string {
	s = secretRE.ReplaceAllString(s, "${1}***${2}")
	if len(s) > 2048 {
		s = s[:2048] + "…"
	}
	return s
}

// Call validates, applies policy, invokes and audits a tool call.
func (g *Gateway) Call(ctx context.Context, caller, toolName string, args map[string]any) CallResult {
	start := time.Now()
	finish := func(r CallResult, reqXML string) CallResult {
		g.mu.Lock()
		g.audit = append(g.audit, AuditEntry{At: start, Tool: toolName, Caller: caller, Status: r.Status,
			Duration: time.Since(start).Milliseconds(), Request: redact(reqXML), Response: redact(r.Raw.Response)})
		if len(g.audit) > 500 {
			g.audit = g.audit[len(g.audit)-500:]
		}
		g.mu.Unlock()
		return r
	}
	fail := func(status, msg string) CallResult {
		return finish(CallResult{IsError: true, Status: status, Text: msg}, "")
	}
	t, svc, err := g.Reg.Tool(toolName)
	if err != nil {
		return fail("error", fmt.Sprintf("unknown tool %q", toolName))
	}
	if !t.Enabled {
		return fail("denied", "tool is disabled")
	}
	if svc.ReadOnly && !t.Annotations.ReadOnlyHint {
		return fail("denied", fmt.Sprintf("service %s is read-only; %s is not marked read-only", svc.Slug, t.Name))
	}
	if !g.Guard.Allow(caller + ":" + toolName) {
		return fail("denied", "rate limit exceeded")
	}
	if args == nil {
		args = map[string]any{}
	}
	if v := g.validator(t); v != nil {
		if err := v.Validate(args); err != nil {
			return fail("error", "invalid arguments: "+firstLine(err.Error()))
		}
	}
	cctx, cancel := context.WithTimeout(ctx, g.Cfg.CallTimeout)
	defer cancel()
	res, raw, err := g.Inv.Call(cctx, svc, t, args)
	g.noteHealth(svc.Slug)
	var f *invoke.Fault
	switch {
	case errors.As(err, &f):
		b, _ := json.Marshal(map[string]any{"fault": f})
		return finish(CallResult{IsError: true, Status: "fault", Fault: f, Raw: raw, Text: string(b),
			Structured: map[string]any{"fault": f}}, raw.Request)
	case err != nil:
		return finish(CallResult{IsError: true, Status: "error", Raw: raw, Text: err.Error()}, raw.Request)
	}
	m, _ := res.(map[string]any)
	if m == nil {
		m = map[string]any{"value": res}
	}
	b, _ := json.Marshal(m)
	return finish(CallResult{Structured: m, Status: "ok", Raw: raw, Text: string(b)}, raw.Request)
}

func (g *Gateway) noteHealth(slug string) {
	dead := g.Inv.Dead(slug)
	g.Reg.Mutate(slug, func(s *domain.Service) {
		switch {
		case dead:
			s.Status = "dead"
		case s.Status == "dead" || s.Status == "alive":
			s.Status = "alive"
		}
	})
}

// Audit returns recent calls, newest first.
func (g *Gateway) Audit(n int) []AuditEntry {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]AuditEntry, 0, n)
	for i := len(g.audit) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, g.audit[i])
	}
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
