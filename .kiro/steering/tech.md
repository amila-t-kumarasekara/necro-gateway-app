# Tech
- Go 1.23+, stdlib `net/http` (1.22 ServeMux patterns), `slog`. Persistence is a JSON file (AES-GCM for secrets); Postgres/Redis are a documented follow-up.
- XML: `internal/xmlx` (encoding/xml based DOM). Never enable entity expansion; DOCTYPE with ENTITY is rejected.
- MCP: hand-rolled JSON-RPC 2.0 (`internal/mcpserver`); tool `inputSchema` root must be `type: object`.
- JSON Schema draft 2020-12; arguments validated with santhosh-tekuri/jsonschema/v6.
- Property-based tests: `pgregory.net/rapid` (NOT Hypothesis — this is a Go project). Name them `TestProp*`.
- Table-driven unit tests; golden files in `testdata/golden`, refresh with `make golden`.
- Errors: wrap with `%w`; no panics in request paths.
- Every exported func has a doc comment.
- Shell note: avoid `cd` in one-liners on this machine (zoxide hook can hang); use absolute paths or `go -C`.
