// Package discovery detects the protocol of a legacy endpoint and raises its
// operations as tools.
package discovery

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"

	"necro-gateway/internal/discovery/soap"
	"necro-gateway/internal/discovery/xmlrpc"
	"necro-gateway/internal/domain"
	"necro-gateway/internal/invoke"
	"necro-gateway/internal/llm"
	"necro-gateway/internal/xmlx"
)

// HTTP is the network capability discovery needs.
type HTTP interface {
	Get(ctx context.Context, url string) ([]byte, int, error)
	Post(ctx context.Context, url, contentType string, body []byte, headers map[string]string) ([]byte, int, error)
}

// Options tune a discovery run.
type Options struct {
	Slug     string
	Name     string
	DocsURL  string
	DocsText string
	Manifest []byte
	Auth     *domain.AuthConfig
	LLM      llm.Client
	Logf     func(level, format string, args ...any)
}

// Outcome is a successful discovery.
type Outcome struct {
	Protocol domain.Protocol
	Name     string
	WSDLURL  string
	Endpoint string
	Era      string
	Tools    []*domain.Tool
	Warnings []string
}

// Discover probes sourceURL and returns the tools it exposes.
func Discover(ctx context.Context, h HTTP, sourceURL string, o Options) (*Outcome, error) {
	logf := o.Logf
	if logf == nil {
		logf = func(string, string, ...any) {}
	}
	u, err := url.Parse(sourceURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid URL %q", sourceURL)
	}
	slug := o.Slug
	nameGuess := o.Name

	if len(o.Manifest) > 0 {
		m, err := xmlrpc.ParseManifest(o.Manifest)
		if err != nil {
			return nil, err
		}
		if slug == "" {
			slug = domain.Slugify(firstNonEmpty(nameGuess, m.Service))
		}
		ep := firstNonEmpty(m.Endpoint, sourceURL)
		logf("info", "manifest: %d methods raised from YAML", len(m.Methods))
		return &Outcome{Protocol: domain.ProtocolXMLRPC, Name: firstNonEmpty(nameGuess, m.Service), Endpoint: ep,
			Era: "XML-RPC · circa 1999", Tools: xmlrpc.ToolsFromSpecs(slug, m.Methods, "manifest")}, nil
	}

	// --- SOAP: locate WSDL ---
	logf("info", "probing %s for a WSDL…", sourceURL)
	loc, lerr := soap.Locate(ctx, h.Get, sourceURL, logf)
	if lerr == nil {
		if slug == "" {
			slug = domain.Slugify(firstNonEmpty(nameGuess, wsdlName(loc.Body), nameFromURL(u)))
		}
		fetch := func(ctx context.Context, x string) ([]byte, error) {
			b, st, err := h.Get(ctx, x)
			if err != nil {
				return nil, err
			}
			if st >= 400 {
				return nil, fmt.Errorf("HTTP %d", st)
			}
			return b, nil
		}
		r := soap.NewResolver(fetch)
		r.Logf = logf
		r.Seed(loc.URL, loc.Body)
		if err := r.LoadWSDL(ctx, loc.URL); err != nil {
			return nil, fmt.Errorf("resolving WSDL: %w", err)
		}
		logf("info", "resolved %d WSDL document(s), %d schema(s)", len(r.WSDLs), r.Schemas.Len())
		fallback := sourceURL
		if i := strings.IndexByte(fallback, '?'); i >= 0 {
			fallback = fallback[:i]
		}
		d, err := soap.Describe(r, slug, fallback)
		if err != nil {
			return nil, err
		}
		if len(d.Tools) == 0 {
			return nil, fmt.Errorf("WSDL parsed but yielded no operations")
		}
		era := "SOAP 1.1 · circa 2003"
		if d.Tools[0].Binding.SOAPVersion == "1.2" {
			era = "SOAP 1.2 · circa 2007"
		}
		for _, t := range d.Tools {
			if t.Binding.Use == "encoded" {
				era = "SOAP 1.1 rpc/encoded · circa 1999"
				break
			}
		}
		return &Outcome{Protocol: domain.ProtocolSOAP, Name: firstNonEmpty(nameGuess, d.Name), WSDLURL: loc.URL,
			Endpoint: firstNonEmpty(d.Endpoint, fallback), Era: era, Tools: d.Tools, Warnings: d.Warnings}, nil
	}
	logf("warn", "no WSDL: %v", lerr)

	// --- XML-RPC probe ---
	logf("info", "probing for XML-RPC (system.listMethods)…")
	probe := invoke.EncodeXMLRPCCall("system.listMethods", nil, nil)
	body, status, perr := h.Post(ctx, sourceURL, "text/xml", probe, nil)
	if perr == nil && isMethodResponse(body) {
		if slug == "" {
			slug = domain.Slugify(firstNonEmpty(nameGuess, nameFromURL(u)))
		}
		logf("info", "XML-RPC endpoint detected (HTTP %d)", status)
		call := func(ctx context.Context, method string, params []any) (any, error) {
			b, _, err := h.Post(ctx, sourceURL, "text/xml", invoke.EncodeXMLRPCCall(method, params, nil), authHdr(o.Auth))
			if err != nil {
				return nil, err
			}
			return invoke.DecodeXMLRPCResponse(b)
		}
		out := &Outcome{Protocol: domain.ProtocolXMLRPC, Name: firstNonEmpty(nameGuess, nameFromURL(u)), Endpoint: sourceURL, Era: "XML-RPC · circa 1999"}
		res, err := xmlrpc.Introspect(ctx, call, slug, false)
		if err == nil {
			logf("info", "introspection raised %d method(s)", len(res.Tools))
			out.Tools, out.Warnings = res.Tools, res.Warnings
			return out, nil
		}
		logf("warn", "introspection failed: %v", err)
		// Tier 2: docs
		docs := o.DocsText
		if docs == "" && o.DocsURL != "" {
			b, st, err := h.Get(ctx, o.DocsURL)
			if err != nil || st >= 400 {
				return nil, fmt.Errorf("fetching docs %s: %v (HTTP %d)", o.DocsURL, err, st)
			}
			docs = string(b)
		}
		if docs == "" {
			return nil, fmt.Errorf("XML-RPC endpoint has no introspection; provide docsUrl/docsText or a YAML manifest (%w)", err)
		}
		var specs []domain.MethodSpec
		source := "docs"
		if o.LLM != nil {
			logf("info", "asking the LLM to read the documentation…")
			specs, err = llm.ExtractMethods(ctx, o.LLM, docs)
			source = "llm"
			if err != nil {
				logf("warn", "LLM extraction failed (%v); using deterministic docs parser", err)
				specs, source = nil, "docs"
			}
		}
		if len(specs) == 0 {
			specs = xmlrpc.ParseDocs(docs)
		}
		if len(specs) == 0 {
			return nil, fmt.Errorf("could not extract any methods from the documentation")
		}
		out.Tools = xmlrpc.ToolsFromSpecs(slug, specs, source)
		logf("info", "%d method(s) raised from documentation (source: %s)", len(out.Tools), source)
		return out, nil
	} else if perr != nil {
		logf("warn", "XML-RPC probe failed: %v", perr)
	}

	// --- bare SOAP probe ---
	env := `<?xml version="1.0"?><soap:Envelope xmlns:soap="` + xmlx.NSSoap11 + `"><soap:Body/></soap:Envelope>`
	if b, _, err := h.Post(ctx, sourceURL, "text/xml; charset=utf-8", []byte(env), map[string]string{"SOAPAction": `""`}); err == nil {
		if strings.Contains(string(b), "Fault") && strings.Contains(string(b), "Envelope") {
			return nil, fmt.Errorf("endpoint speaks SOAP but exposes no WSDL (%v); register the WSDL URL instead", lerr)
		}
	}
	return nil, fmt.Errorf("could not identify a SOAP or XML-RPC service at %s (%v); upload a YAML manifest", sourceURL, lerr)
}

func isMethodResponse(b []byte) bool {
	n, err := xmlx.ParseBytes(b)
	return err == nil && n.Local == "methodResponse"
}

func authHdr(a *domain.AuthConfig) map[string]string {
	h := map[string]string{}
	if a != nil && a.Type == "basic" {
		h["Authorization"] = "Basic " + basic(a.Username, a.Password)
	}
	if a != nil && a.Type == "header" && a.Header != "" {
		h[a.Header] = a.Value
	}
	return h
}

func wsdlName(body []byte) string {
	n, err := xmlx.ParseBytes(body)
	if err != nil {
		return ""
	}
	if s := n.Child("service"); s != nil {
		return s.Attr("name")
	}
	return n.Attr("name")
}

func nameFromURL(u *url.URL) string {
	p := strings.Trim(u.Path, "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		p = p[i+1:]
	}
	if i := strings.IndexByte(p, '.'); i > 0 {
		p = p[:i]
	}
	if p == "" || strings.EqualFold(p, "RPC2") {
		p = u.Hostname()
	}
	return p
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func basic(u, p string) string { return base64.StdEncoding.EncodeToString([]byte(u + ":" + p)) }
