package invoke

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"necro-gateway/internal/domain"
)

// Poster is the HTTP capability the invoker needs.
type Poster interface {
	Post(ctx context.Context, url, contentType string, body []byte, headers map[string]string) ([]byte, int, error)
}

// Raw carries the wire-level exchange for the "ritual tester".
type Raw struct {
	Request  string `json:"request"`
	Response string `json:"response"`
	Status   int    `json:"status"`
}

// ErrCircuitOpen means the service is considered dead.
var ErrCircuitOpen = errors.New("circuit open: service is dead (too many consecutive failures)")

// Breaker thresholds.
const (
	BreakerThreshold = 5
	BreakerCooldown  = 60 * time.Second
)

type breakerState struct {
	fails int
	until time.Time
}

// Invoker performs legacy calls.
type Invoker struct {
	HTTP    Poster
	Retries int // retries for read-only tools (default 2)

	mu sync.Mutex
	br map[string]*breakerState
}

// New creates an invoker.
func New(h Poster) *Invoker { return &Invoker{HTTP: h, Retries: 2, br: map[string]*breakerState{}} }

// Dead reports whether the breaker for a service is open.
func (iv *Invoker) Dead(slug string) bool {
	iv.mu.Lock()
	defer iv.mu.Unlock()
	b := iv.br[slug]
	return b != nil && time.Now().Before(b.until)
}

func (iv *Invoker) record(slug string, ok bool) {
	iv.mu.Lock()
	defer iv.mu.Unlock()
	b := iv.br[slug]
	if b == nil {
		b = &breakerState{}
		iv.br[slug] = b
	}
	if ok {
		b.fails, b.until = 0, time.Time{}
		return
	}
	b.fails++
	if b.fails >= BreakerThreshold {
		b.until = time.Now().Add(BreakerCooldown)
	}
}

func authHeaders(a *domain.AuthConfig) map[string]string {
	h := map[string]string{}
	if a == nil {
		return h
	}
	switch a.Type {
	case "basic":
		h["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(a.Username+":"+a.Password))
	case "header":
		if a.Header != "" {
			h[a.Header] = a.Value
		}
	}
	return h
}

// Call invokes tool t on service s. A legacy fault is returned as *Fault.
func (iv *Invoker) Call(ctx context.Context, s *domain.Service, t *domain.Tool, args map[string]any) (any, Raw, error) {
	if iv.Dead(s.Slug) {
		return nil, Raw{}, ErrCircuitOpen
	}
	if args == nil {
		args = map[string]any{}
	}
	var req *Request
	var err error
	switch s.Protocol {
	case domain.ProtocolSOAP:
		req, err = BuildSOAPRequest(t, args, s.Auth)
	case domain.ProtocolXMLRPC:
		req, err = buildXMLRPC(t, args)
	default:
		err = fmt.Errorf("unknown protocol %q", s.Protocol)
	}
	if err != nil {
		return nil, Raw{}, fmt.Errorf("build request: %w", err)
	}
	headers := authHeaders(s.Auth)
	for k, v := range req.Headers {
		headers[k] = v
	}
	raw := Raw{Request: string(req.Body)}
	attempts := 1
	if t.Annotations.ReadOnlyHint {
		attempts += iv.Retries
	}
	var body []byte
	var status int
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, raw, ctx.Err()
			case <-time.After(time.Duration(i) * 300 * time.Millisecond):
			}
		}
		body, status, err = iv.HTTP.Post(ctx, s.Endpoint, req.ContentType, req.Body, headers)
		if err == nil && status < 500 {
			break
		}
		if err == nil && looksLikeFault(body) { // a fault on HTTP 500 is a valid answer
			break
		}
	}
	raw.Response, raw.Status = string(body), status
	if err != nil {
		iv.record(s.Slug, false)
		return nil, raw, fmt.Errorf("transport: %w", err)
	}
	var res any
	switch s.Protocol {
	case domain.ProtocolSOAP:
		res, err = ParseSOAPResponse(t, body)
	default:
		res, err = DecodeXMLRPCResponse(body)
		if err == nil {
			if _, isMap := res.(map[string]any); !isMap {
				res = map[string]any{"value": res}
			}
		}
	}
	var f *Fault
	if errors.As(err, &f) {
		iv.record(s.Slug, true)
		return nil, raw, err
	}
	if err != nil {
		iv.record(s.Slug, status < 500 && status != 0)
		if status >= 400 {
			return nil, raw, fmt.Errorf("HTTP %d: %s", status, snippet(body))
		}
		return nil, raw, err
	}
	iv.record(s.Slug, true)
	return res, raw, nil
}

func looksLikeFault(b []byte) bool {
	s := string(b)
	return strings.Contains(s, "Fault>") || strings.Contains(s, "<fault>")
}

func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func buildXMLRPC(t *domain.Tool, args map[string]any) (*Request, error) {
	var params []any
	var hints []map[string]any
	var schema struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	_ = jsonUnmarshal(t.InputSchema, &schema)
	if len(t.Binding.ParamOrder) == 1 && t.Binding.ParamOrder[0] == "args" {
		if a, ok := args["args"].([]any); ok {
			params = a
		}
	} else {
		for _, name := range t.Binding.ParamOrder {
			v, ok := args[name]
			if !ok {
				break // trailing optional params omitted
			}
			params = append(params, v)
			hints = append(hints, schema.Properties[name])
		}
	}
	return &Request{Body: EncodeXMLRPCCall(t.Binding.MethodName, params, hints), ContentType: "text/xml"}, nil
}
