# Structure
```
cmd/necro            CLI: serve | mcp --stdio | discover | call
internal/domain      core types + naming (imports nothing)
internal/xmlx        namespace-aware XML DOM + element builder
internal/schema      XSD parse + XSD→JSON Schema + XML shape tree
internal/discovery   detect protocol → soap/ (locator, resolver, wsdl11) | xmlrpc/ (introspect, manifest, docs)
internal/invoke      JSON⇄XML marshalling, SOAP/XML-RPC codecs, transport, circuit breaker
internal/policy      SSRF-safe dialer, allowlists, rate limit
internal/registry    services/tools store, persistence, change events
internal/app         Gateway service layer (register, call, audit)
internal/mcpserver   MCP over stdio + Streamable HTTP
internal/a2a         agent card + message/send
internal/web         REST API + haunted dashboard
internal/llm         optional LLM assist
graveyard/           fake legacy services for the demo
```
Dependency rules: `domain` imports nothing; `discovery` → `schema`; `invoke` never imports `discovery`; surfaces (`mcpserver`, `a2a`, `web`) talk to `app`, not to each other (they share `mcpserver.Authorized`).
