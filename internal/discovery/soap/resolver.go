// Package soap discovers SOAP services from WSDL documents.
package soap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"necro-gateway/internal/schema"
	"necro-gateway/internal/xmlx"
)

// Resolver limits.
const (
	MaxImportDepth = 20
	MaxDocuments   = 200
	MaxTotalBytes  = 50 << 20
	MaxDocBytes    = 10 << 20
)

// Fetch retrieves a document body.
type Fetch func(ctx context.Context, url string) ([]byte, error)

// WSDLDoc is one parsed WSDL definitions document.
type WSDLDoc struct {
	URL  string
	Node *xmlx.Node
	TNS  string
}

// Resolver fetches a WSDL and every document it imports or includes, exactly
// once per absolute URL, with cycle protection and size limits.
type Resolver struct {
	Fetch   Fetch
	Logf    func(level, format string, args ...any)
	WSDLs   []*WSDLDoc
	Schemas *schema.Set
	// Fetched counts network fetches per URL (used by property tests).
	Fetched map[string]int

	visited map[string]bool
	seeded  map[string][]byte
	docs    int
	bytes   int64
}

// NewResolver creates a resolver.
func NewResolver(f Fetch) *Resolver {
	return &Resolver{Fetch: f, Schemas: schema.NewSet(), Fetched: map[string]int{},
		visited: map[string]bool{}, seeded: map[string][]byte{}}
}

// Seed supplies an already-fetched body so it is not requested again.
func (r *Resolver) Seed(u string, body []byte) { r.seeded[canon(u)] = body }

func (r *Resolver) logf(level, f string, a ...any) {
	if r.Logf != nil {
		r.Logf(level, f, a...)
	}
}

func canon(u string) string {
	if i := strings.IndexByte(u, '#'); i >= 0 {
		u = u[:i]
	}
	return u
}

func resolveURL(base, ref string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	rr, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	return canon(b.ResolveReference(rr).String()), nil
}

func (r *Resolver) load(ctx context.Context, u string, depth int) (*xmlx.Node, error) {
	if depth > MaxImportDepth {
		return nil, fmt.Errorf("import depth exceeds %d at %s", MaxImportDepth, u)
	}
	if r.docs >= MaxDocuments {
		return nil, fmt.Errorf("more than %d documents while resolving imports", MaxDocuments)
	}
	r.docs++
	body, ok := r.seeded[u]
	if !ok {
		var err error
		r.Fetched[u]++
		body, err = r.Fetch(ctx, u)
		if err != nil {
			return nil, fmt.Errorf("fetch %s: %w", u, err)
		}
	}
	r.bytes += int64(len(body))
	if r.bytes > MaxTotalBytes {
		return nil, fmt.Errorf("resolved documents exceed %d bytes", MaxTotalBytes)
	}
	n, err := xmlx.Parse(bytes.NewReader(body), MaxDocBytes)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", u, err)
	}
	return n, nil
}

// LoadWSDL fetches and processes a WSDL (and, recursively, its imports).
func (r *Resolver) LoadWSDL(ctx context.Context, u string) error {
	return r.loadWSDL(ctx, canon(u), 0)
}

func (r *Resolver) loadWSDL(ctx context.Context, u string, depth int) error {
	if r.visited[u] {
		return nil
	}
	r.visited[u] = true
	n, err := r.load(ctx, u, depth)
	if err != nil {
		return err
	}
	switch n.Local {
	case "definitions", "description":
		doc := &WSDLDoc{URL: u, Node: n, TNS: n.Attr("targetNamespace")}
		r.WSDLs = append(r.WSDLs, doc)
		r.logf("info", "parsed %s (%s)", u, n.Local)
		for _, c := range n.Children {
			switch c.Local {
			case "import":
				loc := c.Attr("location")
				if loc == "" {
					continue
				}
				abs, err := resolveURL(u, loc)
				if err != nil {
					return err
				}
				r.logf("info", "wsdl:import %s", abs)
				if err := r.loadWSDL(ctx, abs, depth+1); err != nil {
					return err
				}
			case "types":
				for _, s := range c.Kids("schema") {
					if err := r.addSchema(ctx, s, u, "", depth+1); err != nil {
						return err
					}
				}
			}
		}
		if n.Local == "description" { // WSDL 2.0
			for _, c := range n.Children {
				if c.Local == "types" {
					continue
				}
				if c.Local == "import" || c.Local == "include" {
					if loc := c.Attr("location"); loc != "" {
						abs, err := resolveURL(u, loc)
						if err == nil {
							if err := r.loadWSDL(ctx, abs, depth+1); err != nil {
								return err
							}
						}
					}
				}
			}
		}
		return nil
	case "schema":
		return r.addSchema(ctx, n, u, "", depth)
	}
	return fmt.Errorf("%s: root element <%s> is neither WSDL nor XSD", u, n.Local)
}

func (r *Resolver) addSchema(ctx context.Context, n *xmlx.Node, base, inheritNS string, depth int) error {
	sc := r.Schemas.Add(n, inheritNS)
	for _, c := range n.Children {
		switch c.Local {
		case "import", "include", "redefine":
			loc := c.Attr("schemaLocation")
			if loc == "" {
				continue
			}
			abs, err := resolveURL(base, loc)
			if err != nil {
				return err
			}
			if r.visited[abs] {
				continue
			}
			r.visited[abs] = true
			if depth+1 > MaxImportDepth {
				return fmt.Errorf("import depth exceeds %d at %s", MaxImportDepth, abs)
			}
			doc, err := r.load(ctx, abs, depth+1)
			if err != nil {
				return err
			}
			r.logf("info", "xsd:%s %s", c.Local, abs)
			if doc.Local != "schema" {
				return errors.New(abs + ": not an xsd:schema")
			}
			inh := ""
			if c.Local != "import" {
				inh = sc.TNS // chameleon include
			}
			if err := r.addSchema(ctx, doc, abs, inh, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}
