package main

import (
	"fmt"
	"io"
	"net/http"
	"sync"

	"necro-gateway/internal/invoke"
)

type rpcMethod struct {
	help string
	sig  [][]any // [[ret, params...]]
	fn   func(params []any) (any, int, string)
}

type rpcServer struct {
	methods    map[string]*rpcMethod
	introspect bool
}

func (s *rpcServer) dispatch(name string, params []any) []byte {
	if s.introspect {
		switch name {
		case "system.listMethods":
			var names []any
			for n := range s.methods {
				names = append(names, n)
			}
			names = append(names, "system.listMethods", "system.methodSignature", "system.methodHelp", "system.multicall")
			return invoke.EncodeXMLRPCResponse(names)
		case "system.methodSignature":
			if len(params) == 1 {
				if m := s.methods[fmt.Sprint(params[0])]; m != nil {
					var out []any
					for _, sg := range m.sig {
						out = append(out, sg)
					}
					return invoke.EncodeXMLRPCResponse(out)
				}
			}
			return invoke.EncodeXMLRPCResponse("undef")
		case "system.methodHelp":
			if len(params) == 1 {
				if m := s.methods[fmt.Sprint(params[0])]; m != nil {
					return invoke.EncodeXMLRPCResponse(m.help)
				}
			}
			return invoke.EncodeXMLRPCResponse("")
		case "system.multicall":
			var results []any
			if len(params) == 1 {
				calls, _ := params[0].([]any)
				for _, c := range calls {
					cm, _ := c.(map[string]any)
					n, _ := cm["methodName"].(string)
					p, _ := cm["params"].([]any)
					res, err := invoke.DecodeXMLRPCResponse(s.dispatch(n, p))
					if f, ok := err.(*invoke.Fault); ok {
						results = append(results, map[string]any{"faultCode": 1, "faultString": f.String})
					} else {
						results = append(results, []any{res})
					}
				}
			}
			return invoke.EncodeXMLRPCResponse(results)
		}
	}
	m := s.methods[name]
	if m == nil {
		return invoke.EncodeXMLRPCFault(-32601, "server error. requested method not found: "+name)
	}
	v, code, msg := m.fn(params)
	if code != 0 {
		return invoke.EncodeXMLRPCFault(code, msg)
	}
	return invoke.EncodeXMLRPCResponse(v)
}

func (s *rpcServer) handler(docs string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			if docs != "" && r.URL.Path == "/docs.html" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				io.WriteString(w, docs)
				return
			}
			http.Error(w, "XML-RPC endpoint: POST only", http.StatusMethodNotAllowed)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		name, params, err := invoke.DecodeXMLRPCCall(body)
		w.Header().Set("Content-Type", "text/xml")
		if err != nil {
			w.Write(invoke.EncodeXMLRPCFault(-32700, "parse error: "+err.Error()))
			return
		}
		w.Write(s.dispatch(name, params))
	}
}

func asInt(v any) int {
	switch x := v.(type) {
	case int64:
		return int(x)
	case float64:
		return int(x)
	}
	return -1
}

// ----- Graveyard Inventory (with introspection) -----

type plot struct {
	ID       int
	Row, Col string
	Occupant string
	Reserved bool
}

func newInventory() *rpcServer {
	var mu sync.Mutex
	plots := []*plot{{1, "A", "1", "Ebenezer Dust", false}, {2, "A", "2", "", false}, {3, "B", "7", "", false}, {4, "C", "13", "Lord Voidmort", false}}
	toMap := func(p *plot) map[string]any {
		return map[string]any{"id": p.ID, "row": p.Row, "col": p.Col, "occupant": p.Occupant, "reserved": p.Reserved}
	}
	s := &rpcServer{introspect: true, methods: map[string]*rpcMethod{}}
	s.methods["inv.listPlots"] = &rpcMethod{help: "List every plot in the graveyard.", sig: [][]any{{"array"}},
		fn: func([]any) (any, int, string) {
			mu.Lock()
			defer mu.Unlock()
			var out []any
			for _, p := range plots {
				out = append(out, toMap(p))
			}
			return out, 0, ""
		}}
	s.methods["inv.getPlot"] = &rpcMethod{help: "Fetch a plot (tombstone) by its integer id.", sig: [][]any{{"struct", "int"}},
		fn: func(p []any) (any, int, string) {
			mu.Lock()
			defer mu.Unlock()
			if len(p) != 1 {
				return nil, -32602, "expected 1 parameter"
			}
			for _, x := range plots {
				if x.ID == asInt(p[0]) {
					return toMap(x), 0, ""
				}
			}
			return nil, 404, fmt.Sprintf("no plot %v", p[0])
		}}
	s.methods["inv.reservePlot"] = &rpcMethod{help: "Reserve a plot for a named occupant.", sig: [][]any{{"struct", "int", "string"}},
		fn: func(p []any) (any, int, string) {
			mu.Lock()
			defer mu.Unlock()
			if len(p) != 2 {
				return nil, -32602, "expected 2 parameters"
			}
			for _, x := range plots {
				if x.ID == asInt(p[0]) {
					if x.Occupant != "" || x.Reserved {
						return nil, 409, "plot already taken"
					}
					x.Reserved, x.Occupant = true, fmt.Sprint(p[1])
					return toMap(x), 0, ""
				}
			}
			return nil, 404, fmt.Sprintf("no plot %v", p[0])
		}}
	return s
}

// ----- Silent Morgue (no introspection, docs page only) -----

const morgueDocs = `<!doctype html><html><head><title>Silent Morgue API</title></head><body>
<h1>Silent Morgue XML-RPC API (v0.9, last updated 2003)</h1>
<p>Endpoint: POST /RPC2. This server does not support introspection.</p>
<ul>
<li><code>morgue.listDrawers()</code> → array — List all drawers and their occupants.</li>
<li><code>morgue.getDrawer(drawerId: int)</code> → struct — Fetch one drawer by id.</li>
<li><code>morgue.checkIn(name: string, drawerId: int)</code> → struct — Check a new occupant into a drawer.</li>
</ul></body></html>`

func newMorgue() *rpcServer {
	var mu sync.Mutex
	drawers := map[int]string{1: "John Doe", 2: "", 3: "Jane Roe"}
	s := &rpcServer{introspect: false, methods: map[string]*rpcMethod{}}
	view := func(id int) map[string]any { return map[string]any{"drawerId": id, "occupant": drawers[id]} }
	s.methods["morgue.listDrawers"] = &rpcMethod{fn: func([]any) (any, int, string) {
		mu.Lock()
		defer mu.Unlock()
		var out []any
		for id := 1; id <= 3; id++ {
			out = append(out, view(id))
		}
		return out, 0, ""
	}}
	s.methods["morgue.getDrawer"] = &rpcMethod{fn: func(p []any) (any, int, string) {
		mu.Lock()
		defer mu.Unlock()
		if len(p) != 1 {
			return nil, -32602, "bad arity"
		}
		if _, ok := drawers[asInt(p[0])]; !ok {
			return nil, 404, "no such drawer"
		}
		return view(asInt(p[0])), 0, ""
	}}
	s.methods["morgue.checkIn"] = &rpcMethod{fn: func(p []any) (any, int, string) {
		mu.Lock()
		defer mu.Unlock()
		if len(p) != 2 {
			return nil, -32602, "bad arity"
		}
		id := asInt(p[1])
		if cur, ok := drawers[id]; !ok || cur != "" {
			return nil, 409, "drawer unavailable"
		}
		drawers[id] = fmt.Sprint(p[0])
		return view(id), 0, ""
	}}
	return s
}
