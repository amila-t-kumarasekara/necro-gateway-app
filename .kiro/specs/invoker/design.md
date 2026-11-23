# Design — Invoker
`marshal.go` (shape-driven JSON→`xmlx.Elem`, response decoding, multiRef ctx) · `soap.go` (envelope, fault parsing) · `xmlrpc.go` (codec + server-side helpers used by the graveyard) · `transport.go` (HTTP, retries, breaker, raw exchange capture for the tester). Faults are values of `*invoke.Fault`; the app layer maps them to `isError` MCP results.
