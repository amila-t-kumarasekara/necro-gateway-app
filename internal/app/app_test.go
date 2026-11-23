package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"necro-gateway/internal/domain"
	"necro-gateway/internal/invoke"
)

// fakeXMLRPC is a tiny XML-RPC server with introspection.
func fakeXMLRPC(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "post only", 405)
			return
		}
		buf := make([]byte, 1<<16)
		n, _ := r.Body.Read(buf)
		m, p, err := invoke.DecodeXMLRPCCall(buf[:n])
		if err != nil {
			w.Write(invoke.EncodeXMLRPCFault(1, err.Error()))
			return
		}
		switch m {
		case "system.listMethods":
			w.Write(invoke.EncodeXMLRPCResponse([]any{"x.getThing", "x.deleteThing"}))
		case "system.methodSignature":
			w.Write(invoke.EncodeXMLRPCResponse([]any{[]any{"string", "int"}}))
		case "system.methodHelp":
			w.Write(invoke.EncodeXMLRPCResponse("help for " + p[0].(string)))
		case "x.getThing", "x.deleteThing":
			w.Write(invoke.EncodeXMLRPCResponse(map[string]any{"ok": true, "method": m}))
		default:
			w.Write(invoke.EncodeXMLRPCFault(-32601, "no such method"))
		}
	}))
}

func newGW(t *testing.T, mod func(*Config)) *Gateway {
	t.Helper()
	cfg := Config{AllowPrivate: true, CallTimeout: 5e9, SecretKey: "k"}
	if mod != nil {
		mod(&cfg)
	}
	g, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestRegisterAndCallXMLRPC(t *testing.T) {
	srv := fakeXMLRPC(t)
	defer srv.Close()
	g := newGW(t, nil)
	svc, err := g.Register(context.Background(), RegisterRequest{URL: srv.URL, Name: "things"})
	if err != nil {
		t.Fatal(err)
	}
	if svc.Protocol != domain.ProtocolXMLRPC || len(svc.Tools) != 2 {
		t.Fatalf("unexpected service: %+v", svc)
	}
	res := g.Call(context.Background(), "test", "things__x_get_thing", map[string]any{"arg0": float64(1)})
	if res.IsError || res.Structured["method"] != "x.getThing" {
		t.Fatalf("call failed: %+v", res)
	}
	// schema validation: wrong type
	bad := g.Call(context.Background(), "test", "things__x_get_thing", map[string]any{"arg0": "nope"})
	if !bad.IsError || !strings.Contains(bad.Text, "invalid arguments") {
		t.Fatalf("expected validation error, got %+v", bad)
	}
}

func TestReadOnlyModeDeniesMutations(t *testing.T) {
	srv := fakeXMLRPC(t)
	defer srv.Close()
	g := newGW(t, nil)
	if _, err := g.Register(context.Background(), RegisterRequest{URL: srv.URL, Name: "ro", ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	if r := g.Call(context.Background(), "t", "ro__x_get_thing", map[string]any{"arg0": float64(1)}); r.IsError {
		t.Fatalf("read tool should pass: %+v", r)
	}
	r := g.Call(context.Background(), "t", "ro__x_delete_thing", map[string]any{"arg0": float64(1)})
	if !r.IsError || r.Status != "denied" {
		t.Fatalf("destructive tool must be denied in read-only mode: %+v", r)
	}
}

func TestSSRFBlockedByDefault(t *testing.T) {
	srv := fakeXMLRPC(t) // listens on 127.0.0.1
	defer srv.Close()
	g := newGW(t, func(c *Config) { c.AllowPrivate = false })
	_, err := g.Register(context.Background(), RegisterRequest{URL: srv.URL})
	if err == nil {
		t.Fatal("loopback target must be blocked when NECRO_ALLOW_PRIVATE is off")
	}
	svc, _ := g.Reg.Service(g.Reg.Services()[0].Slug)
	logs := ""
	for _, l := range svc.Log {
		logs += l.Message
	}
	if !strings.Contains(logs, "private address") && !strings.Contains(logs, "blocked") {
		t.Errorf("expected policy message in discovery log, got %q", logs)
	}
}

func TestBadSchemes(t *testing.T) {
	g := newGW(t, nil)
	for _, u := range []string{"file:///etc/passwd", "gopher://x", "ftp://x/y"} {
		if _, err := g.RegisterAsync(RegisterRequest{URL: u}); err == nil {
			t.Errorf("%s should be rejected", u)
		}
	}
}

func TestOnlyAllowHosts(t *testing.T) {
	g := newGW(t, func(c *Config) { c.OnlyAllowHosts = []string{"graveyard.internal"} })
	if _, err := g.RegisterAsync(RegisterRequest{URL: "http://evil.example/x"}); err == nil {
		t.Fatal("host outside the allowlist must be rejected")
	}
}

func TestRateLimit(t *testing.T) {
	srv := fakeXMLRPC(t)
	defer srv.Close()
	g := newGW(t, func(c *Config) { c.RateLimit = 2 })
	if _, err := g.Register(context.Background(), RegisterRequest{URL: srv.URL, Name: "rl"}); err != nil {
		t.Fatal(err)
	}
	var denied int
	for i := 0; i < 4; i++ {
		if r := g.Call(context.Background(), "c", "rl__x_get_thing", map[string]any{"arg0": float64(1)}); r.Status == "denied" {
			denied++
		}
	}
	if denied != 2 {
		t.Fatalf("expected 2 denied calls, got %d", denied)
	}
}

func TestPersistenceEncryptsSecrets(t *testing.T) {
	srv := fakeXMLRPC(t)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "data.json")
	g := newGW(t, func(c *Config) { c.DataPath = path })
	_, err := g.Register(context.Background(), RegisterRequest{URL: srv.URL, Name: "sec",
		Auth: &domain.AuthConfig{Type: "basic", Username: "admin", Password: "hunter2-secret"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "hunter2-secret") {
		t.Fatal("password stored in plaintext")
	}
	g2 := newGW(t, func(c *Config) { c.DataPath = path })
	svc, err := g2.Reg.Service("sec")
	if err != nil || svc.Auth == nil || svc.Auth.Password != "hunter2-secret" {
		t.Fatalf("auth not restored after reload: %+v %v", svc, err)
	}
	if len(g2.Reg.Tools("sec", false)) != 2 {
		t.Error("tools not restored")
	}
}

func TestRedactAudit(t *testing.T) {
	out := redact(`<wsse:Password Type="x">topsecret</wsse:Password>`)
	if strings.Contains(out, "topsecret") {
		t.Fatalf("password leaked into audit log: %s", out)
	}
}
