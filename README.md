# 🪦 Necro-Gateway

> **Raise dead APIs and let modern agents talk to them.**

Necro-Gateway discovers legacy **SOAP/WSDL** and **XML-RPC** services and exposes every operation as an **MCP tool**, with an **A2A agent card** on top. Point it at a 2005 enterprise endpoint and Claude, Kiro, or any MCP/A2A agent can call it within seconds.

Built for Kiroween 2026 (category: Frankenstein). Architecture and plan: [`NECRO-GATEWAY.md`](NECRO-GATEWAY.md).

## Quick start

```bash
make build                 # bin/necro + bin/graveyard
./bin/graveyard &          # fake legacy services on :8001-8004
NECRO_ALLOW_PRIVATE=true ./bin/necro serve     # dashboard, REST, MCP, A2A on :8080
```
or `make up` (docker compose: gateway + graveyard).

| Demo service | URL | What it is |
|---|---|---|
| Crypt Bank | `http://localhost:8001/CryptBank` | SOAP 1.1 **rpc/encoded**, Axis-style multiRef responses |
| Haunted Hotel | `http://localhost:8002/HauntedHotel` | SOAP 1.2 document/literal, WCF-style split WSDL/XSD imports, enums, choice, inheritance |
| Graveyard Inventory | `http://localhost:8003/RPC2` | XML-RPC with introspection (+ multicall) |
| Silent Morgue | `http://localhost:8004/RPC2` | XML-RPC **without** introspection — register with docs `http://localhost:8004/docs.html` |

```bash
./bin/necro discover http://localhost:8001/CryptBank
./bin/necro call http://localhost:8001/CryptBank get_balance '{"accountId":"666"}'
make e2e                   # register → list → call through the stdio MCP server
```

Open <http://localhost:8080>: the **Graveyard** (tombstones), **Séance** (live discovery log over SSE), **Tool crypt** (JSON Schema + generated **Ritual tester** showing the raw SOAP/XML-RPC exchange) and **Connect** (copy-paste config).

## Connect an agent

**Kiro / Claude Desktop (stdio)** — `.kiro/settings/mcp.json` is already in the repo:
```json
{ "mcpServers": { "necro-gateway": { "command": "./bin/necro", "args": ["mcp", "--stdio"],
  "env": { "NECRO_ALLOW_PRIVATE": "true" } } } }
```
Then ask: *"Register http://localhost:8001/CryptBank and tell me the balance of account 666."* The agent uses the `necro__register_service` meta-tool, the new tools appear (`notifications/tools/list_changed`), and it calls `crypt_bank__get_balance`.

**MCP over HTTP** — `POST /mcp` (all tools) or `POST /mcp/{slug}` (one service); `GET /mcp` with `Accept: text/event-stream` streams `list_changed`.

**A2A** — card at `/.well-known/agent-card.json`, JSON-RPC at `POST /a2a` (`message/send`, `tasks/get`). Send a data part `{"tool": "...", "arguments": {...}}`; free text is routed by an LLM when `NECRO_LLM_API_KEY` is set.

## Configuration

| Variable | Meaning |
|---|---|
| `NECRO_ADDR` | listen address (default `:8080`) |
| `NECRO_DATA` | state file (default `necro-data.json`); credentials inside are AES-GCM encrypted |
| `NECRO_SECRET_KEY` | key material for the above — **change it** |
| `NECRO_ALLOW_PRIVATE` | `true` to allow loopback/private targets (local demo only; SSRF block is on by default) |
| `NECRO_ALLOW_HOSTS` / `NECRO_ONLY_HOSTS` | hostnames exempt from the private-range block / strict registration allowlist |
| `NECRO_API_KEYS` | comma-separated bearer tokens for HTTP MCP, A2A and mutating REST calls |
| `NECRO_RATE_LIMIT` | calls per minute per caller+tool (0 = off) |
| `NECRO_PUBLIC_URL` | URL advertised in the A2A card / connect page |
| `NECRO_LLM_API_KEY`, `NECRO_LLM_MODEL` | optional: Anthropic key for docs→signatures extraction and A2A routing |

## Supported features

| Area | Status |
|---|---|
| Protocol detection (WSDL probes, `?disco`, XML-RPC probe, bare-SOAP hint) | ✅ |
| WSDL 1.1: imports/includes (cycle-safe, limits), SOAP 1.1/1.2, doc/literal wrapped+bare, rpc/literal, rpc/encoded (+multiRef) | ✅ |
| XSD → JSON Schema 2020-12 (enums, choice, extension, arrays, nillable, recursion via `$defs`, soapenc arrays) | ✅ |
| XML-RPC: introspection + multicall, YAML manifest, docs parser, LLM-from-docs | ✅ (no live probe-validation of LLM output) |
| MCP: stdio + Streamable HTTP, tools/resources/prompts, meta-tools, list_changed | ✅ |
| A2A: card, `message/send` (structured + LLM router), `tasks/get` | ✅ (no streaming/push) |
| Security: SSRF-safe dialer + redirect checks, XXE/DOCTYPE rejection, size/depth limits, read-only mode, rate limit, secret encryption + redaction, circuit breaker | ✅ |
| Dashboard + REST API + `/metrics` | ✅ (`html/template` + vanilla JS rather than templ/htmx) |
| Kiro: steering, 6 specs, hooks, custom agents, MCP config, Power, Crew config | ✅ (Crew config unverified against a live Crew workspace) |
| WSDL 2.0 | ❌ detected and reported as unsupported |
| Postgres / Redis persistence & pub/sub | ❌ JSON file store; list_changed is in-process only |
| OpenTelemetry traces | ❌ (`slog` JSON logs + Prometheus-style `/metrics` only) |
| Fly.io deployment | ❌ Dockerfile + compose are provided; not deployed |
| WS-Security beyond UsernameToken, MTOM | ❌ non-goals |

## Testing

```bash
make test      # unit, golden, integration (race-safe)
make prop      # property tests P2–P9 with 500 cases each (pgregory.net/rapid)
make golden    # refresh testdata/golden after changing a fixture
make e2e       # needs python3; drives the stdio MCP server against the graveyard
```
Property tests cover: SOAP body round-trip (P2), XML-RPC round-trip (P3), tool-count/name validity (P4), recursion termination (P5), import-graph single fetch (P6), fault handling/no panics (P7), `required` ⇔ `minOccurs≥1` (P8), sanitizer idempotence (P9). P1 (schema-validity of marshalled output) is covered only indirectly by P2.

**First real bug found by PBT:** for a *recursive root type*, `Mapper.finish` wrapped the bare `$ref` in `{"value": …}` and dropped `required` (caught by `TestPropRequiredMatchesMinOccurs`, fixed in `internal/schema/mapper.go`).

## Layout
See [`.kiro/steering/structure.md`](.kiro/steering/structure.md). Kiro assets live in [`.kiro/`](.kiro) (never gitignore it), the Power bundle in [`power/`](power), the Crew bot in [`crew/`](crew).

## License
MIT — see [LICENSE](LICENSE).

*Don't migrate the dead — raise them.* 🕯️
