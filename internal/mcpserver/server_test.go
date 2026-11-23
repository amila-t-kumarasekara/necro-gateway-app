package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"necro-gateway/internal/app"
	"necro-gateway/internal/domain"
	"necro-gateway/internal/invoke"
)

func fixture(t *testing.T) (*Server, func()) {
	t.Helper()
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m, p, _ := invoke.DecodeXMLRPCCall(body)
		switch m {
		case "system.listMethods":
			w.Write(invoke.EncodeXMLRPCResponse([]any{"s.getName"}))
		case "system.methodSignature":
			w.Write(invoke.EncodeXMLRPCResponse([]any{[]any{"string", "int"}}))
		case "system.methodHelp":
			w.Write(invoke.EncodeXMLRPCResponse("Name lookup"))
		default:
			w.Write(invoke.EncodeXMLRPCResponse("name-" + strings.TrimSpace(toS(p[0]))))
		}
	}))
	g, err := app.New(app.Config{AllowPrivate: true, CallTimeout: 5e9, SecretKey: "k", PublicURL: "http://x", APIKeys: nil})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Register(context.Background(), app.RegisterRequest{URL: legacy.URL, Name: "names"}); err != nil {
		t.Fatal(err)
	}
	return New(g), legacy.Close
}

func toS(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func rpc(t *testing.T, s *Server, scope, msg string) map[string]any {
	t.Helper()
	r := s.Handle(context.Background(), scope, "test", []byte(msg))
	if r == nil {
		return nil
	}
	b, _ := json.Marshal(r)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func TestInitializeAndToolsList(t *testing.T) {
	s, done := fixture(t)
	defer done()
	init := rpc(t, s, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	res := init["result"].(map[string]any)
	if res["protocolVersion"] != "2025-03-26" || res["capabilities"].(map[string]any)["tools"].(map[string]any)["listChanged"] != true {
		t.Fatalf("bad initialize: %v", res)
	}
	if rpc(t, s, "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`) != nil {
		t.Error("notifications must not get a response")
	}
	tools := rpc(t, s, "", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)["result"].(map[string]any)["tools"].([]any)
	names := map[string]map[string]any{}
	for _, x := range tools {
		m := x.(map[string]any)
		names[m["name"].(string)] = m
		if m["inputSchema"].(map[string]any)["type"] != "object" {
			t.Errorf("%s: inputSchema root must be an object", m["name"])
		}
	}
	for _, want := range []string{"necro__register_service", "necro__list_services", "names__s_get_name"} {
		if names[want] == nil {
			t.Errorf("missing tool %s", want)
		}
	}
	if names["names__s_get_name"]["annotations"].(map[string]any)["readOnlyHint"] != true {
		t.Error("read-only heuristic not surfaced as annotation")
	}
	// scoped endpoint hides meta-tools
	scoped := rpc(t, s, "names", `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)["result"].(map[string]any)["tools"].([]any)
	if len(scoped) != 1 {
		t.Errorf("scoped list should only contain the service's tools, got %d", len(scoped))
	}
}

func TestToolsCall(t *testing.T) {
	s, done := fixture(t)
	defer done()
	r := rpc(t, s, "", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"names__s_get_name","arguments":{"arg0":7}}}`)["result"].(map[string]any)
	if r["isError"] != false || r["structuredContent"].(map[string]any)["value"] != "name-7" {
		t.Fatalf("unexpected result: %v", r)
	}
	bad := rpc(t, s, "", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"names__s_get_name","arguments":{"arg0":"x"}}}`)["result"].(map[string]any)
	if bad["isError"] != true {
		t.Error("schema violation must surface as isError")
	}
	unknown := rpc(t, s, "", `{"jsonrpc":"2.0","id":3,"method":"nope"}`)
	if unknown["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Errorf("unknown method: %v", unknown)
	}
}

func TestStreamableHTTPAuth(t *testing.T) {
	s, done := fixture(t)
	defer done()
	s.G.Cfg.APIKeys = []string{"secret"}
	mux := http.NewServeMux()
	s.Mount(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	post := func(tok string) int {
		req, _ := http.NewRequest("POST", srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if post("") != 401 || post("wrong") != 401 || post("secret") != 200 {
		t.Fatal("bearer auth not enforced")
	}
}

func TestStdioListChangedNotification(t *testing.T) {
	s, done := fixture(t)
	defer done()
	pr, pw := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = s.ServeStdio(ctx, pr, outW); outW.Close() }()
	rd := bufio.NewScanner(outR)
	go func() {
		_, _ = pw.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"))
	}()
	if !rd.Scan() || !strings.Contains(rd.Text(), `"id":1`) {
		t.Fatalf("no ping reply: %q", rd.Text())
	}
	s.G.Reg.Touch() // simulates a registration elsewhere
	if !rd.Scan() || !strings.Contains(rd.Text(), "notifications/tools/list_changed") {
		t.Fatalf("expected list_changed, got %q", rd.Text())
	}
	cancel()
	pw.Close()
}

var _ = domain.ProtocolSOAP
