# Design — MCP/A2A
`mcpserver.Server.Handle` is transport-agnostic JSON-RPC; stdio and HTTP only frame it. Both surfaces call `app.Gateway.Call`, which validates → applies policy (enabled, read-only, rate limit) → invokes → audits.
