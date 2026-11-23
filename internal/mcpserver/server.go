// Package mcpserver implements a Model Context Protocol server (tools,
// resources, prompts) over stdio and Streamable HTTP on top of the gateway.
package mcpserver

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"necro-gateway/internal/app"
	"necro-gateway/internal/domain"
)

// SupportedVersions lists the MCP protocol revisions this server speaks.
var SupportedVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const pageSize = 100

// Server is the MCP surface.
type Server struct {
	G *app.Gateway
}

// New creates the server.
func New(g *app.Gateway) *Server { return &Server{G: g} }

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func errResp(id json.RawMessage, code int, msg string) *rpcResponse {
	if id == nil {
		id = json.RawMessage("null")
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{code, msg}}
}

// Handle processes one JSON-RPC message. scope limits tools to one service
// slug ("" = all). It returns nil for notifications.
func (s *Server) Handle(ctx context.Context, scope, caller string, raw []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return errResp(nil, -32700, "parse error")
	}
	isNote := len(req.ID) == 0
	reply := func(result any) *rpcResponse {
		if isNote {
			return nil
		}
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
	}
	if strings.HasPrefix(req.Method, "notifications/") {
		return nil
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver := SupportedVersions[0]
		for _, v := range SupportedVersions {
			if v == p.ProtocolVersion {
				ver = v
			}
		}
		return reply(map[string]any{
			"protocolVersion": ver,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": true},
				"resources": map[string]any{},
				"prompts":   map[string]any{},
			},
			"serverInfo":   map[string]any{"name": "necro-gateway", "title": "Necro-Gateway", "version": "0.1.0"},
			"instructions": "Raises legacy SOAP/WSDL and XML-RPC services as tools. Use necro__register_service to add a new endpoint.",
		})
	case "ping":
		return reply(map[string]any{})
	case "tools/list":
		var p struct {
			Cursor string `json:"cursor"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return reply(s.listTools(scope, p.Cursor))
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			return errResp(req.ID, -32602, "tools/call requires a name")
		}
		return reply(s.callTool(ctx, scope, caller, p.Name, p.Arguments))
	case "resources/list":
		return reply(s.listResources())
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		_ = json.Unmarshal(req.Params, &p)
		res, err := s.readResource(ctx, p.URI)
		if err != nil {
			return errResp(req.ID, -32002, err.Error())
		}
		return reply(res)
	case "prompts/list":
		return reply(map[string]any{"prompts": []any{map[string]any{
			"name": "summon_service", "title": "Summon a legacy service",
			"description": "Register and explore a legacy SOAP or XML-RPC endpoint",
			"arguments":   []any{map[string]any{"name": "url", "description": "Endpoint or WSDL URL", "required": true}},
		}}})
	case "prompts/get":
		var p struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Name != "summon_service" {
			return errResp(req.ID, -32602, "unknown prompt")
		}
		return reply(map[string]any{"description": "Summon a legacy service", "messages": []any{map[string]any{
			"role": "user", "content": map[string]any{"type": "text", "text": fmt.Sprintf(
				"Register the legacy endpoint %s with necro__register_service, list the tools that were raised, and explain what each one does before calling anything that modifies data.", p.Arguments["url"])}}}})
	}
	if isNote {
		return nil
	}
	return errResp(req.ID, -32601, "method not found: "+req.Method)
}

func toolJSON(t *domain.Tool) map[string]any {
	ann := map[string]any{
		"title":           t.Title,
		"readOnlyHint":    t.Annotations.ReadOnlyHint,
		"destructiveHint": t.Annotations.DestructiveHint,
		"idempotentHint":  t.Annotations.IdempotentHint,
		"openWorldHint":   true,
	}
	out := map[string]any{
		"name": t.Name, "title": t.Title, "description": t.Description,
		"inputSchema": json.RawMessage(t.InputSchema), "annotations": ann,
	}
	if len(t.OutputSchema) > 0 {
		out["outputSchema"] = json.RawMessage(t.OutputSchema)
	}
	return out
}

var metaTools = []map[string]any{
	{
		"name": "necro__register_service", "title": "Register legacy service",
		"description": "Discover a legacy SOAP/WSDL or XML-RPC endpoint and raise every operation as a tool. Accepts a WSDL URL, a bare SOAP endpoint, or an XML-RPC endpoint.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
			"url":      map[string]any{"type": "string", "description": "Endpoint or WSDL URL"},
			"name":     map[string]any{"type": "string", "description": "Optional service name (becomes the tool prefix)"},
			"docsUrl":  map[string]any{"type": "string", "description": "Documentation URL for XML-RPC endpoints without introspection"},
			"readOnly": map[string]any{"type": "boolean", "description": "Block every operation not recognised as read-only"},
		}, "required": []string{"url"}},
		"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": true},
	},
	{
		"name": "necro__list_services", "title": "List services",
		"description": "List the registered legacy services and their tool names.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		"annotations": map[string]any{"readOnlyHint": true, "destructiveHint": false},
	},
	{
		"name": "necro__rediscover", "title": "Rediscover service",
		"description": "Re-run discovery for a registered service (e.g. after its WSDL changed).",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
			"slug": map[string]any{"type": "string"}}, "required": []string{"slug"}},
		"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true},
	},
}

func (s *Server) listTools(scope, cursor string) map[string]any {
	var all []any
	if scope == "" {
		for _, m := range metaTools {
			all = append(all, m)
		}
	}
	for _, t := range s.G.Reg.Tools(scope, false) {
		all = append(all, toolJSON(t))
	}
	start := 0
	if cursor != "" {
		if n, err := strconv.Atoi(cursor); err == nil && n >= 0 && n < len(all) {
			start = n
		}
	}
	end := start + pageSize
	res := map[string]any{}
	if end < len(all) {
		res["nextCursor"] = strconv.Itoa(end)
	} else {
		end = len(all)
	}
	res["tools"] = all[start:end]
	return res
}

func textResult(text string, isErr bool, structured map[string]any) map[string]any {
	r := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isErr}
	if structured != nil && !isErr {
		r["structuredContent"] = structured
	}
	return r
}

func (s *Server) callTool(ctx context.Context, scope, caller, name string, args map[string]any) map[string]any {
	switch name {
	case "necro__register_service":
		if scope != "" {
			return textResult("registration is not available on a scoped endpoint", true, nil)
		}
		url, _ := args["url"].(string)
		if url == "" {
			return textResult("url is required", true, nil)
		}
		req := app.RegisterRequest{URL: url}
		req.Name, _ = args["name"].(string)
		req.DocsURL, _ = args["docsUrl"].(string)
		req.ReadOnly, _ = args["readOnly"].(bool)
		cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		svc, err := s.G.Register(cctx, req)
		if err != nil {
			return textResult("discovery failed: "+err.Error(), true, nil)
		}
		return textResult(summary(svc), false, nil)
	case "necro__list_services":
		var b strings.Builder
		for _, svc := range s.G.Reg.Services() {
			b.WriteString(summary(svc) + "\n")
		}
		if b.Len() == 0 {
			b.WriteString("No services registered. Use necro__register_service.")
		}
		return textResult(b.String(), false, nil)
	case "necro__rediscover":
		slug, _ := args["slug"].(string)
		svc, err := s.G.Rediscover(ctx, slug)
		if err != nil {
			return textResult("rediscovery failed: "+err.Error(), true, nil)
		}
		return textResult(summary(svc), false, nil)
	}
	if scope != "" {
		if t, _, err := s.G.Reg.Tool(name); err != nil || t.ServiceSlug != scope {
			return textResult(fmt.Sprintf("unknown tool %q for service %s", name, scope), true, nil)
		}
	}
	res := s.G.Call(ctx, caller, name, args)
	return textResult(res.Text, res.IsError, res.Structured)
}

func summary(svc *domain.Service) string {
	var names []string
	for _, t := range svc.Tools {
		names = append(names, t.Name)
	}
	return fmt.Sprintf("%s [%s, %s, status=%s] endpoint=%s tools(%d): %s", svc.Slug, svc.Protocol, svc.Era, svc.Status, svc.Endpoint, len(names), strings.Join(names, ", "))
}

func (s *Server) listResources() map[string]any {
	var rs []any
	for _, svc := range s.G.Reg.Services() {
		rs = append(rs, map[string]any{"uri": "necro://services/" + svc.Slug + "/tools", "name": svc.Slug + " tools", "mimeType": "application/json"})
		if svc.WSDLURL != "" {
			rs = append(rs, map[string]any{"uri": "necro://services/" + svc.Slug + "/wsdl", "name": svc.Slug + " WSDL", "mimeType": "text/xml"})
		}
	}
	return map[string]any{"resources": rs}
}

func (s *Server) readResource(ctx context.Context, uri string) (map[string]any, error) {
	rest, ok := strings.CutPrefix(uri, "necro://services/")
	if !ok {
		return nil, fmt.Errorf("unknown resource %q", uri)
	}
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("unknown resource %q", uri)
	}
	svc, err := s.G.Reg.Service(parts[0])
	if err != nil {
		return nil, fmt.Errorf("unknown service %q", parts[0])
	}
	switch parts[1] {
	case "tools":
		var ts []any
		for _, t := range svc.Tools {
			ts = append(ts, toolJSON(t))
		}
		b, _ := json.MarshalIndent(ts, "", "  ")
		return map[string]any{"contents": []any{map[string]any{"uri": uri, "mimeType": "application/json", "text": string(b)}}}, nil
	case "wsdl":
		if svc.WSDLURL == "" {
			return nil, fmt.Errorf("service has no WSDL")
		}
		b, st, err := s.G.HTTP.Get(ctx, svc.WSDLURL)
		if err != nil || st >= 400 {
			return nil, fmt.Errorf("fetching WSDL failed")
		}
		return map[string]any{"contents": []any{map[string]any{"uri": uri, "mimeType": "text/xml", "text": string(b)}}}, nil
	}
	return nil, fmt.Errorf("unknown resource %q", uri)
}

// ---------- Streamable HTTP ----------

func newSessionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Authorized checks the bearer token when API keys are configured.
func Authorized(g *app.Gateway, r *http.Request) bool {
	if len(g.Cfg.APIKeys) == 0 {
		return true
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	for _, k := range g.Cfg.APIKeys {
		if subtle.ConstantTimeCompare([]byte(tok), []byte(k)) == 1 {
			return true
		}
	}
	return false
}

// Mount registers /mcp and /mcp/{slug}.
func (s *Server) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, r *http.Request) { s.post(w, r, "") })
	mux.HandleFunc("POST /mcp/{slug}", func(w http.ResponseWriter, r *http.Request) { s.post(w, r, r.PathValue("slug")) })
	mux.HandleFunc("GET /mcp", s.sse)
	mux.HandleFunc("GET /mcp/{slug}", s.sse)
	mux.HandleFunc("DELETE /mcp", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
}

func (s *Server) post(w http.ResponseWriter, r *http.Request, scope string) {
	if !Authorized(s.G, r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="necro-gateway"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if scope != "" {
		if _, err := s.G.Reg.Service(scope); err != nil {
			http.Error(w, "unknown service", http.StatusNotFound)
			return
		}
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	body = []byte(strings.TrimSpace(string(body)))
	w.Header().Set("Content-Type", "application/json")
	if len(body) > 0 && body[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(body, &batch); err != nil {
			_ = json.NewEncoder(w).Encode(errResp(nil, -32700, "parse error"))
			return
		}
		var out []*rpcResponse
		for _, m := range batch {
			if resp := s.Handle(r.Context(), scope, "mcp", m); resp != nil {
				out = append(out, resp)
			}
		}
		if len(out) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	var probe rpcRequest
	_ = json.Unmarshal(body, &probe)
	if probe.Method == "initialize" {
		w.Header().Set("Mcp-Session-Id", newSessionID())
	}
	resp := s.Handle(r.Context(), scope, "mcp", body)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// sse streams notifications/tools/list_changed to HTTP clients.
func (s *Server) sse(w http.ResponseWriter, r *http.Request) {
	if !Authorized(s.G, r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		http.Error(w, "this endpoint streams server notifications; send Accept: text/event-stream", http.StatusNotAcceptable)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	fmt.Fprint(w, ": necro-gateway\n\n")
	fl.Flush()
	ch, cancel := s.G.Reg.Subscribe()
	defer cancel()
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case _, ok := <-ch:
			if !ok {
				return
			}
			fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n")
			fl.Flush()
		}
	}
}

// ---------- stdio ----------

// ServeStdio serves newline-delimited JSON-RPC until in is closed.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	var wmu sync.Mutex
	write := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		wmu.Lock()
		defer wmu.Unlock()
		_, _ = out.Write(append(b, '\n'))
	}
	ch, cancel := s.G.Reg.Subscribe()
	defer cancel()
	go func() {
		for range ch {
			write(map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"})
		}
	}()
	var wg sync.WaitGroup
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := append([]byte(nil), sc.Bytes()...)
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if line[0] == '[' {
				var batch []json.RawMessage
				if json.Unmarshal(line, &batch) == nil {
					var outs []*rpcResponse
					for _, m := range batch {
						if r := s.Handle(ctx, "", "stdio", m); r != nil {
							outs = append(outs, r)
						}
					}
					if len(outs) > 0 {
						write(outs)
					}
				}
				return
			}
			if r := s.Handle(ctx, "", "stdio", line); r != nil {
				write(r)
			}
		}()
	}
	wg.Wait()
	return sc.Err()
}
