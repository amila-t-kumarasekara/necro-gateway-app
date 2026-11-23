// Command necro is the Necro-Gateway CLI.
//
//	necro serve                      run the dashboard, REST API, MCP (HTTP) and A2A server
//	necro mcp --stdio                run an MCP server over stdio (for Kiro / Claude Desktop)
//	necro discover <url> [--docs u]  register nothing; print the tools a URL would expose
//	necro call <url> <tool> [json]   discover, then call one tool (handy for debugging)
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"time"

	"necro-gateway/internal/a2a"
	"necro-gateway/internal/app"
	"necro-gateway/internal/mcpserver"
	"necro-gateway/internal/web"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "mcp":
		err = mcpStdio(os.Args[2:])
	case "discover":
		err = discoverCmd(os.Args[2:])
	case "call":
		err = callCmd(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "necro:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `🪦 necro — raise dead APIs

  necro serve [--addr :8080]
  necro mcp --stdio
  necro discover <url> [--docs <docs-url>] [--manifest file.yaml]
  necro call <url> <tool-suffix> [json-args]
`)
}

func newGateway(persist bool) (*app.Gateway, error) {
	cfg := app.ConfigFromEnv()
	if !persist {
		cfg.DataPath = ""
	}
	return app.New(cfg)
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", envOr("NECRO_ADDR", ":8080"), "listen address")
	_ = fs.Parse(args)
	g, err := newGateway(true)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mcpserver.New(g).Mount(mux)
	a2a.New(g).Mount(mux)
	web.New(g).Mount(mux)
	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		<-sig
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	slog.Info("necro-gateway listening", "addr", *addr, "services", len(g.Reg.Services()))
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	return nil
}

func mcpStdio(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	stdio := fs.Bool("stdio", false, "serve over stdio")
	_ = fs.Parse(args)
	if !*stdio {
		return fmt.Errorf("only --stdio is supported here; use `necro serve` for Streamable HTTP")
	}
	g, err := newGateway(true)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	return mcpserver.New(g).ServeStdio(ctx, os.Stdin, os.Stdout)
}

func discoverCmd(args []string) error {
	fs := flag.NewFlagSet("discover", flag.ExitOnError)
	docs := fs.String("docs", "", "documentation URL (XML-RPC without introspection)")
	manifest := fs.String("manifest", "", "YAML manifest file")
	full := fs.Bool("json", false, "print full tool JSON")
	if len(args) == 0 {
		return fmt.Errorf("usage: necro discover <url>")
	}
	url := args[0]
	_ = fs.Parse(args[1:])
	g, err := newGateway(false)
	if err != nil {
		return err
	}
	req := app.RegisterRequest{URL: url, DocsURL: *docs}
	if *manifest != "" {
		b, err := os.ReadFile(*manifest)
		if err != nil {
			return err
		}
		req.Manifest = string(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	svc, err := g.Register(ctx, req)
	if svc == nil {
		if s, e := g.Reg.Service(g.Reg.Services()[0].Slug); e == nil {
			for _, l := range s.Log {
				fmt.Fprintf(os.Stderr, "[%s] %s\n", l.Level, l.Message)
			}
		}
		return err
	}
	for _, l := range svc.Log {
		fmt.Fprintf(os.Stderr, "[%s] %s\n", l.Level, l.Message)
	}
	fmt.Printf("%s — %s (%s) endpoint=%s\n", svc.Slug, svc.Era, svc.Protocol, svc.Endpoint)
	for _, t := range svc.Tools {
		fmt.Printf("  • %-40s %s\n", t.Name, t.Description)
		if *full {
			b, _ := json.MarshalIndent(t, "    ", "  ")
			fmt.Println("    " + string(b))
		}
	}
	return nil
}

func callCmd(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: necro call <url> <tool-name> [json]")
	}
	g, err := newGateway(false)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	svc, err := g.Register(ctx, app.RegisterRequest{URL: args[0]})
	if err != nil {
		return err
	}
	var a map[string]any
	if len(args) > 2 {
		if err := json.Unmarshal([]byte(args[2]), &a); err != nil {
			return fmt.Errorf("arguments: %w", err)
		}
	}
	name := args[1]
	if _, _, err := g.Reg.Tool(name); err != nil {
		name = svc.Slug + "__" + args[1]
	}
	res := g.Call(ctx, "cli", name, a)
	fmt.Fprintln(os.Stderr, "--- request ---\n"+res.Raw.Request+"\n--- response ---\n"+res.Raw.Response)
	fmt.Println(res.Text)
	if res.IsError {
		return fmt.Errorf("call failed (%s)", res.Status)
	}
	return nil
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
