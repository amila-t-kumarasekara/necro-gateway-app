# 🪦 Necro-Gateway — Architecture → Implementation Plan

> **Raise dead APIs and let modern agents talk to them.**
> Necro-Gateway discovers legacy **SOAP/WSDL** and **XML-RPC** services and exposes every operation as an **MCP tool**, with an **A2A agent card** on top. You point it at a 2005 enterprise endpoint, and Claude, Kiro or any other MCP/A2A agent can call it within seconds.

| | |
|---|---|
| **Hackathon** | Kiroween 2026 (Devpost) |
| **Category** | Frankenstein (stitches legacy enterprise protocols onto 2026 agent protocols) |
| **Bonus targets** | Best Startup Project, Best Kiro Crew App, Bonus Blog, Social Blitz, Best Demo |
| **Deadline** | **Dec 4, 2026, 2:00 PM PT = Dec 5, 03:30 IST** (aim to submit Dec 4 evening IST) |
| **Team size** | 1–3 |
| **Language** | Go |

---

## Table of contents
1. [Goals and non-goals](#1-goals-and-non-goals)
2. [System architecture](#2-system-architecture)
3. [Tech stack](#3-tech-stack)
4. [Repository layout](#4-repository-layout)
5. [Core domain model](#5-core-domain-model)
6. [Discovery engine — SOAP](#6-discovery-engine--soap)
7. [Discovery engine — XML-RPC](#7-discovery-engine--xml-rpc)
8. [XSD → JSON Schema mapper](#8-xsd--json-schema-mapper)
9. [Invoker (runtime calls)](#9-invoker-runtime-calls)
10. [MCP surface](#10-mcp-surface)
11. [A2A surface](#11-a2a-surface)
12. [Persistence and caching](#12-persistence-and-caching)
13. [HTTP API and haunted dashboard](#13-http-api-and-haunted-dashboard)
14. [Security](#14-security)
15. [Demo "graveyard" (fake legacy services)](#15-demo-graveyard-fake-legacy-services)
16. [Kiro integration (the `.kiro/` directory)](#16-kiro-integration-the-kiro-directory)
17. [Testing strategy](#17-testing-strategy)
18. [Deployment](#18-deployment)
19. [Day-by-day implementation plan](#19-day-by-day-implementation-plan)
20. [Submission checklist](#20-submission-checklist)
21. [Risks and mitigations](#21-risks-and-mitigations)
22. [Stretch goals](#22-stretch-goals)

---

## 1. Goals and non-goals

### Goals (MVP — must ship)
- **G1** Register a legacy endpoint by URL. Auto-detect SOAP or XML-RPC.
- **G2** SOAP: locate the WSDL, resolve all imports, and parse WSDL 1.1 (WSDL 2.0 is best-effort). Support SOAP 1.1 and 1.2, plus `document/literal` and `rpc/encoded`.
- **G3** XML-RPC: discover methods through introspection (`system.listMethods`, `methodSignature`, `methodHelp`), with an LLM-from-docs fallback and a YAML manifest fallback.
- **G4** Convert every operation into an MCP tool with a JSON Schema `inputSchema` and `outputSchema`.
- **G5** Serve MCP over **stdio** and **Streamable HTTP**.
- **G6** Publish an **A2A agent card** and handle `message/send`.
- **G7** Invoke the real legacy service at runtime and convert faults to MCP errors.
- **G8** Provide a haunted web dashboard to register services, browse tools and test calls.
- **G9** Ship a docker-compose "graveyard" of fake legacy services for a demo that can't break on camera.
- **G10** Use Kiro extensively: steering, specs, property-based tests, hooks, MCP, custom agent, Power, and Crew.

### Non-goals (for the hackathon)
- Full WS-* stack (WS-Security signing, WS-ReliableMessaging, WS-Addressing). Only WS-Security **UsernameToken** is supported.
- MTOM/SwA attachments.
- CORBA, DCOM, RMI (stretch goal: "more corpses").
- Multi-tenant billing.

---

## 2. System architecture

### 2.1 High-level

```mermaid
flowchart LR
    subgraph Clients["Modern agents (2026)"]
        K[Kiro IDE / CLI]
        C[Claude / any MCP client]
        A[A2A agents]
        CR[Kiro Crew bot in Discord/Slack]
    end

    subgraph NG["Necro-Gateway (Go)"]
        UI[Haunted Dashboard<br/>htmx + templ]
        API[REST Admin API]
        MCP[MCP Server<br/>stdio + Streamable HTTP]
        A2A[A2A Server<br/>agent-card + JSON-RPC]
        REG[Tool Registry]
        DISC[Discovery Engine<br/>SOAP / XML-RPC]
        MAP[XSD → JSON Schema]
        INV[Invoker<br/>JSON ⇄ XML]
        POL[Policy Guard<br/>read-only, allowlist, rate limit]
        LLM[LLM Assist<br/>docs → signatures, descriptions]
    end

    subgraph Store
        PG[(Postgres)]
        RD[(Redis)]
    end

    subgraph Graveyard["Legacy services (1998–2008)"]
        S1[SOAP 1.1 rpc/encoded<br/>Crypt Bank]
        S2[SOAP 1.2 doc/literal<br/>Haunted Hotel]
        X1[XML-RPC<br/>Graveyard Inventory]
        W[Public WSDLs<br/>dneonline calculator]
    end

    K & C --> MCP
    A --> A2A
    CR --> MCP
    UI --> API
    API --> DISC
    DISC --> MAP --> REG
    DISC --> LLM
    REG <--> PG
    REG <--> RD
    MCP --> REG
    A2A --> REG
    MCP --> POL --> INV
    A2A --> POL
    INV --> S1 & S2 & X1 & W
```

### 2.2 Request flows

**Registration (discovery) flow**
```
POST /api/services {url, auth?}
  → Detector: probe URL → SOAP | XML-RPC | unknown
  → SOAP:    WSDL locator → Import resolver → WSDL parser → XSD mapper → ToolDefs
  → XML-RPC: Introspector → (fallback) LLM docs extractor → (fallback) YAML → ToolDefs
  → LLM Assist (optional): fill missing descriptions
  → Registry.Save(service, tools)  → Postgres + Redis cache
  → Emit `notifications/tools/list_changed` to connected MCP sessions
```

**Invocation flow**
```
MCP tools/call {name, arguments}
  → Registry.Lookup(name) → ToolDef + BindingInfo
  → JSON Schema validate(arguments)
  → PolicyGuard (read-only? allowlist? rate limit?)
  → Invoker:
       SOAP:    build envelope (style/use/version) → POST w/ SOAPAction → parse body / fault
       XML-RPC: build methodCall → POST → parse methodResponse / fault
  → result JSON → MCP CallToolResult {structuredContent, content[text]}
  → audit log (Postgres) + metrics
```

### 2.3 Component responsibilities

| Component | Package | Responsibility |
|---|---|---|
| Detector | `internal/discovery` | Decide the protocol from probes |
| WSDL locator | `internal/discovery/soap` | Try `?wsdl`, `?WSDL`, `?singleWsdl`, `.wsdl`, `?disco` |
| Import resolver | `internal/discovery/soap` | Recursive fetch of wsdl/xsd imports and includes, cycle-safe |
| WSDL parser | `internal/discovery/soap` | Build `ServiceDescriptor` from WSDL 1.1 and 2.0 |
| Introspector | `internal/discovery/xmlrpc` | `system.*` calls, using multicall when available |
| Docs extractor | `internal/llm` | Turn docs into method signatures as structured JSON |
| Schema mapper | `internal/schema` | XSD → JSON Schema (draft 2020-12) |
| Registry | `internal/registry` | CRUD for services and tools, cache, change events |
| Invoker | `internal/invoke` | JSON ⇄ XML marshalling and the HTTP transport |
| Policy guard | `internal/policy` | Read-only mode, host allowlist, rate limit, timeouts |
| MCP server | `internal/mcpserver` | Tools list/call, list_changed, stdio and HTTP |
| A2A server | `internal/a2a` | Agent card, `message/send`, task store |
| Admin API and UI | `internal/web` | REST plus the htmx dashboard |

---

## 3. Tech stack

| Concern | Choice | Notes |
|---|---|---|
| Language | Go 1.23+ | Single static binary |
| HTTP | `net/http` + `chi` | |
| XML | `encoding/xml` (parse), `github.com/beevik/etree` (build envelopes dynamically) | `encoding/xml` does not expand external entities, so it is safe against XXE |
| MCP | `github.com/modelcontextprotocol/go-sdk` (official) — fallback `github.com/mark3labs/mcp-go` | stdio + Streamable HTTP |
| A2A | Hand-rolled JSON-RPC 2.0 (small), or `github.com/a2aproject/a2a-go` | |
| XML-RPC client | `github.com/kolo/xmlrpc` or hand-rolled | Hand-rolled gives control over `nil` and i8 extensions |
| JSON Schema validation | `github.com/santhosh-tekuri/jsonschema/v6` | |
| DB | Postgres 16 + `pgx/v5` + `sqlc` | |
| Cache / pubsub | Redis 7 (`go-redis/v9`) | Tool cache and list_changed fan-out |
| LLM | Anthropic / Bedrock / OpenAI via a small interface | Optional; the gateway works without it |
| Property tests | `pgregory.net/rapid` | Kiro PBT targets |
| UI | `templ` + htmx + a small amount of Alpine.js + CSS | Haunted theme |
| Observability | `slog` JSON logs, OpenTelemetry traces, Prometheus `/metrics` | |
| Packaging | Docker multi-stage, docker-compose | |
| Deploy | Fly.io or Render (gateway + Postgres + Redis + graveyard) | Public URL for judges |

---

## 4. Repository layout

```
necro-gateway/
├── .kiro/                         # ⚠️ REQUIRED at repo root, never .gitignore'd
│   ├── steering/
│   │   ├── product.md
│   │   ├── tech.md
│   │   ├── structure.md
│   │   └── legacy-protocols.md
│   ├── specs/
│   │   ├── soap-discovery/        {requirements,design,tasks}.md
│   │   ├── xsd-to-jsonschema/
│   │   ├── xmlrpc-discovery/
│   │   ├── invoker/
│   │   ├── mcp-a2a-surface/
│   │   └── dashboard/
│   ├── hooks/                     # created through the Kiro UI
│   ├── agents/                    # custom agents (wsdl-archaeologist, spec-reviewer)
│   └── settings/mcp.json
├── cmd/
│   └── necro/                     # `necro serve`, `necro mcp --stdio`, `necro discover <url>`
├── internal/
│   ├── discovery/
│   │   ├── detect.go
│   │   ├── soap/   locator.go resolver.go wsdl11.go wsdl20.go qname.go binding.go
│   │   └── xmlrpc/ introspect.go manifest.go
│   ├── schema/     xsd.go mapper.go registry.go
│   ├── invoke/     soap_envelope.go soap_response.go xmlrpc_codec.go transport.go faults.go
│   ├── registry/   registry.go cache.go events.go
│   ├── policy/     guard.go
│   ├── mcpserver/  server.go tools.go
│   ├── a2a/        card.go jsonrpc.go tasks.go
│   ├── llm/        client.go docs_extractor.go describer.go
│   ├── web/        api.go handlers.go views/*.templ static/
│   ├── store/      queries.sql db.go (sqlc)
│   └── domain/     types.go
├── graveyard/                     # fake legacy services for the demo
│   ├── crypt-bank/      (SOAP 1.1 rpc/encoded, Python spyne or Go)
│   ├── haunted-hotel/   (SOAP 1.2 document/literal, WCF-style ?singleWsdl, split imports)
│   └── graveyard-inventory/ (XML-RPC, Python SimpleXMLRPCServer + introspection)
├── testdata/
│   ├── wsdl/   (real-world WSDLs: calculator, nasty recursive, split-import, rpc-encoded)
│   └── golden/ (expected tool JSON snapshots)
├── power/                         # Kiro Power bundle
├── crew/                          # Kiro Crew config (bonus)
├── migrations/
├── docker-compose.yml
├── Dockerfile
├── Makefile
├── LICENSE                        # MIT or Apache-2.0 (must be detectable)
└── README.md
```

---

## 5. Core domain model

```go
// internal/domain/types.go
package domain

type Protocol string
const (
    ProtocolSOAP   Protocol = "soap"
    ProtocolXMLRPC Protocol = "xmlrpc"
)

type Service struct {
    ID          string            // uuid
    Slug        string            // "crypt_bank" — tool name prefix
    Name        string
    Protocol    Protocol
    SourceURL   string            // what the user registered
    WSDLURL     string            // resolved (SOAP only)
    Endpoint    string            // actual POST target
    Auth        *AuthConfig       // basic | wsse-usernametoken | header
    ReadOnly    bool              // policy: block mutating ops
    Status      string            // discovering | alive | dead | error
    DiscoveredAt time.Time
    Tools       []Tool
}

type Tool struct {
    Name         string          // "crypt_bank__get_balance" (^[a-zA-Z0-9_-]{1,64}$)
    Title        string          // "Get Balance"
    Description  string
    InputSchema  json.RawMessage // JSON Schema 2020-12
    OutputSchema json.RawMessage
    Annotations  ToolAnnotations // readOnlyHint, destructiveHint (heuristic + override)
    Binding      Binding         // how to call it
}

type Binding struct {
    // SOAP
    SOAPVersion   string // "1.1" | "1.2"
    Style         string // "document" | "rpc"
    Use           string // "literal" | "encoded"
    SOAPAction    string
    OperationName string
    OperationNS   string
    InputParts    []Part
    OutputParts   []Part
    // XML-RPC
    MethodName    string
    ParamOrder    []string // arg names in positional order
}

type Part struct {
    Name    string
    Element *QName // document style
    Type    *QName // rpc style
}

type QName struct{ Space, Local string }
```

**Tool naming:** `{service_slug}__{snake(operation)}`. If the name is longer than 64 chars, truncate it and add a 6-char hash. Overloaded operations get suffixes: `__2`, `__3`.

**Annotations heuristic:** if the operation name starts with `Get|List|Find|Search|Query|Lookup|Describe|Read|Check`, set `readOnlyHint=true`. If it starts with `Delete|Remove|Cancel|Purge|Drop`, set `destructiveHint=true`. Users can override this in the UI.

---

## 6. Discovery engine — SOAP

### 6.1 Detection
```
probe(url):
  1. GET url            → XML root definitions|description          → SOAP (url is the WSDL)
  2. GET url?wsdl / ?WSDL / ?singleWsdl / url.wsdl                   → SOAP
  3. GET url?disco      → parse <contractRef ref=...>                → SOAP
  4. POST url  <methodCall><methodName>system.listMethods</methodName></methodCall>
                        → <methodResponse>                           → XML-RPC
  5. POST url  minimal SOAP 1.1 envelope → <soap:Fault>              → SOAP (no WSDL: ask user for WSDL)
  6. else unknown → allow manual YAML manifest
```
Every probe has a 5 s timeout, 10 MB max body, and up to 3 redirects. Each redirect target is re-checked against SSRF rules.

### 6.2 Import resolver
```go
type Resolver struct {
    fetch   func(ctx context.Context, url string) ([]byte, error)
    visited map[string]bool
    docs    map[string]*Document     // keyed by absolute URL
    schemas map[string][]*xsd.Schema // keyed by targetNamespace
}
```
- Handles `wsdl:import@location`, `xsd:import@schemaLocation`, `xsd:include@schemaLocation` and `xsd:redefine` (best-effort).
- Resolves relative URLs against the parent document URL.
- Inline `<types><xsd:schema>` blocks get registered under their targetNamespace. An `include` with no namespace inherits the parent's (chameleon include).
- Limits: depth ≤ 20, total documents ≤ 200, total bytes ≤ 50 MB.

### 6.3 Namespace-aware parsing
`encoding/xml` doesn't resolve QName **values** such as `type="tns:Foo"`. Use a custom `UnmarshalXML` that captures the `xmlns:*` attributes in scope at each element, and store `nsScope map[prefix]uri` on every node that holds a QName attribute. `qname.Resolve("tns:Foo", scope)` then returns `QName{uri, "Foo"}`.

### 6.4 WSDL 1.1 walk
```
for each service/port:
    binding  = bindings[port.binding]
    soapVer  = binding has soap12:binding ? "1.2" : "1.1"
    style    = binding.soap:binding@style (default "document")
    endpoint = port.soap:address@location
    portType = portTypes[binding.type]
    for each portType.operation op:
        bop       = binding.operation[op.name]
        action    = bop.soap:operation@soapAction
        opStyle   = bop.soap:operation@style || style
        use       = bop.input.soap:body@use (literal|encoded)
        ns        = bop.input.soap:body@namespace (rpc)
        inMsg     = messages[op.input.message]
        outMsg    = messages[op.output.message]
        input     = schema.ForMessage(inMsg, opStyle)   // see §8
        output    = schema.ForMessage(outMsg, opStyle)
        emit Tool
```
- **Document/literal wrapped** (the most common case): the message has one part whose element shares the operation's name. Unwrap it so the tool arguments are the wrapper element's children, not `{AddRequest: {...}}`.
- **Document/literal bare:** each part becomes a top-level property.
- **RPC:** each part becomes a property typed by `part@type`.
- If several ports expose the same portType (for example a SOAP 1.1 port and a 1.2 port), prefer **SOAP 1.1**, since it's more interoperable, and dedupe.

### 6.5 WSDL 2.0 (best-effort)
Map `interface/operation` → tool and `binding` (wsoap) → Binding, using `service/endpoint@address`.

---

## 7. Discovery engine — XML-RPC

### Tier 1 — introspection
```
methods  = system.listMethods()
if system.multicall supported:
    batch signatures + help in chunks of 50
else:
    sequential, concurrency 4
for m in methods (skip system.* unless includeSystem):
    sigs = methodSignature(m)   // [[ret, p1, p2...], ...] or "undef"
    help = methodHelp(m)
```

| XML-RPC | JSON Schema |
|---|---|
| `int`, `i4`, `i8` | `{"type":"integer"}` |
| `double` | `{"type":"number"}` |
| `boolean` | `{"type":"boolean"}` |
| `string` | `{"type":"string"}` |
| `dateTime.iso8601` | `{"type":"string","format":"date-time"}` |
| `base64` | `{"type":"string","contentEncoding":"base64"}` |
| `array` | `{"type":"array"}` |
| `struct` | `{"type":"object"}` |
| `nil` (extension) | `{"type":"null"}` |

Input schema: `{"type":"object","properties":{"arg0":...,"arg1":...},"required":[...]}` with `ParamOrder` stored. If there are several signatures, use `oneOf`. If the signature is `undef`, use `{"args":{"type":"array"}}`.

### Tier 2 — LLM from docs
The user supplies a docs URL or pasted text. Send it to the LLM with a strict JSON output schema:
```json
{"methods":[{"name":"inv.getItem","description":"...","params":[{"name":"itemId","type":"int","required":true}],"returns":"struct"}]}
```
Then validate each returned method with a live probe call (a wrong arity usually returns a distinctive fault), and mark tools as `source: "llm"` in the UI so users can see the AI produced them.

### Tier 3 — YAML manifest
```yaml
service: graveyard_inventory
protocol: xmlrpc
endpoint: http://localhost:8003/RPC2
methods:
  - name: inv.getItem
    description: Fetch a tombstone by ID
    params: [{ name: itemId, type: int }]
```

---

## 8. XSD → JSON Schema mapper

### 8.1 Rules

| XSD | JSON Schema |
|---|---|
| `string`, `normalizedString`, `token`, `anyURI`, `QName` | `string` |
| `dateTime` / `date` / `time` / `duration` | `string` + `format` (`date-time`/`date`/`time`/`duration`) |
| `int`, `integer`, `long`, `short`, `byte`, unsigned* | `integer` (+ min/max for unsigned and byte) |
| `decimal` | `string` with pattern `^-?\d+(\.\d+)?$` (avoids losing precision on money) |
| `float`, `double` | `number` |
| `boolean` | `boolean` |
| `base64Binary` / `hexBinary` | `string` + `contentEncoding` |
| `complexType/sequence`, `all` | `object` + `properties` + `required` (from minOccurs≥1) |
| `choice` | `oneOf` of single-property objects |
| `maxOccurs>1` or `unbounded` | `array` (+ `minItems`/`maxItems`) |
| `minOccurs="0"` | not in `required` |
| `nillable="true"` | `type: [T, "null"]` |
| `simpleType/restriction/enumeration` | `enum` |
| `pattern`, `minLength`, `maxLength`, `minInclusive`… | equivalent keywords |
| `complexContent/extension@base` | merge base properties first (inheritance chain) |
| `simpleContent/extension` | `{"type":"object","properties":{"#text":T, "@attr":...}}` |
| `attribute` | property `@name` |
| `xsd:any`, `anyType` | `{}` (anything) |
| `soapenc:Array` + `wsdl:arrayType="tns:Foo[]"` | `array` of `Foo` |
| recursive type reference | `$ref` to `$defs/{Type}`; inlining depth cap 8 |

### 8.2 Implementation
```go
type Mapper struct {
    schemas map[string][]*xsd.Schema
    defs    map[string]*jsonschema.Schema // $defs, keyed "ns#Local"
    visiting map[QName]bool               // recursion guard → emit $ref
}
func (m *Mapper) ForMessage(msg *Message, style string) (*jsonschema.Schema, error)
func (m *Mapper) ForElement(q QName) (*jsonschema.Schema, error)
func (m *Mapper) ForType(q QName) (*jsonschema.Schema, error)
```
Tool `inputSchema` must have `"type":"object"` at the root (an MCP requirement). Non-object parts are wrapped.

### 8.3 Metadata for marshalling
Alongside the JSON Schema, the mapper produces an **XML shape tree** (element names, namespaces, order, attribute vs. element, `xsi:type` requirements). The invoker uses this tree to build correctly ordered XML, because JSON objects are unordered and `xsd:sequence` order matters.

```go
type XMLShape struct {
    Name     QName
    Kind     string      // simple|complex|array|any
    XSDType  QName
    Attr     bool
    Children []*XMLShape // ordered
    Item     *XMLShape   // arrays
    Qualified bool       // elementFormDefault
}
```

---

## 9. Invoker (runtime calls)

### 9.1 SOAP request builder
```
Envelope ns: 1.1 → http://schemas.xmlsoap.org/soap/envelope/
             1.2 → http://www.w3.org/2003/05/soap-envelope
Header: WS-Security UsernameToken if auth.type == wsse
Body:
  document/literal → <tns:WrapperElement> children in XMLShape order
  rpc/literal      → <ns:OperationName> <partName>…</partName>
  rpc/encoded      → as rpc + soapenv:encodingStyle + xsi:type="xsd:int" on each value,
                     arrays as soapenc:Array with soapenc:arrayType="xsd:string[3]"
Headers:
  1.1 → Content-Type: text/xml; charset=utf-8 ; SOAPAction: "<action>"
  1.2 → Content-Type: application/soap+xml; charset=utf-8; action="<action>"
```

### 9.2 Response parser
- Find `Body`. If `Fault` is present, return `ToolError{code, string/reason, detail}`. Handle 1.1 (`faultcode`/`faultstring`) and 1.2 (`Code/Value`, `Reason/Text`).
- Otherwise convert the first body child to JSON using the output `XMLShape`, so types are coerced (int, bool, arrays even with a single element).
- For rpc/encoded, follow `href="#id"` multi-ref references (classic Axis 1 behaviour).
- Unknown elements fall back to a generic XML → JSON conversion so data is never dropped.

### 9.3 XML-RPC codec
Encode JSON to `<methodCall>` in `ParamOrder`. Integer-valued numbers become `<int>` and others `<double>`. If the schema says `date-time`, emit `<dateTime.iso8601>`. Decode `<methodResponse>` or `<fault>` (with `faultCode` and `faultString`).

### 9.4 Transport
- Shared `http.Client` with keep-alive, a 30 s default timeout (configurable per service), and 2 retries with backoff, **only for read-only tools**.
- Circuit breaker per service. After 5 consecutive failures the service is marked `dead` 💀 and shows in the UI as a tombstone.
- Audit log row per call (tool, duration, status, truncated request/response).

### 9.5 MCP result shape
```json
{
  "structuredContent": { "balance": "1234.50", "currency": "USD" },
  "content": [{ "type": "text", "text": "{\"balance\":\"1234.50\",\"currency\":\"USD\"}" }],
  "isError": false
}
```

---

## 10. MCP surface

| Feature | Implementation |
|---|---|
| Transports | `necro mcp --stdio` (for Kiro/Claude Desktop) and `POST/GET /mcp` (Streamable HTTP) |
| `tools/list` | From the registry, paginated, optionally filtered per service through `/mcp/{serviceSlug}` |
| `tools/call` | Validate → policy → invoke |
| `notifications/tools/list_changed` | Fired when a service is registered, rediscovered or deleted (Redis pubsub fans out across instances) |
| Resources (nice-to-have) | `necro://services/{slug}/wsdl` exposes the raw WSDL, `necro://services/{slug}/tools` the summary |
| Prompts (nice-to-have) | `summon_service` — "Register and explore a legacy endpoint" |
| Meta-tools | `necro__register_service {url}`, `necro__list_services`, `necro__rediscover {slug}`, so an agent can discover new services on its own |
| Auth (HTTP) | Bearer token per workspace (simple API keys for the hackathon) |

The meta-tool `necro__register_service` makes a good demo moment: in Kiro chat, *"Here's an old endpoint, http://graveyard:8001/CryptBank.asmx — figure it out and get my balance."* The agent registers it, the tools appear, and the agent calls one.

---

## 11. A2A surface

### 11.1 Agent card — `GET /.well-known/agent-card.json`
(Also serve `/.well-known/agent.json` for older clients.)
```json
{
  "protocolVersion": "0.3.0",
  "name": "Necro-Gateway",
  "description": "Speaks fluent SOAP and XML-RPC so you don't have to. Calls legacy enterprise services on your behalf.",
  "url": "https://necro-gateway.fly.dev/a2a",
  "preferredTransport": "JSONRPC",
  "version": "0.1.0",
  "capabilities": { "streaming": false, "pushNotifications": false },
  "defaultInputModes": ["text/plain", "application/json"],
  "defaultOutputModes": ["application/json", "text/plain"],
  "securitySchemes": { "bearer": { "type": "http", "scheme": "bearer" } },
  "security": [{ "bearer": [] }],
  "skills": [
    {
      "id": "crypt_bank",
      "name": "Crypt Bank (SOAP 1.1, 1998)",
      "description": "Account balances and transfers on the legacy core banking system.",
      "tags": ["soap", "banking", "legacy"],
      "examples": ["What's the balance of account 666?"]
    }
  ]
}
```
Each registered service becomes one **skill**. The card is regenerated whenever the registry changes.

### 11.2 `message/send`
- **Structured path:** a `DataPart` with `{ "tool": "crypt_bank__get_balance", "arguments": {...} }` is invoked directly.
- **Natural-language path:** a `TextPart` goes to the LLM router, which picks a tool and fills arguments using the tool schemas (function calling), then invokes it. Returns a `Task` with `status.state = completed` and an artifact holding the JSON result.
- Tasks are stored in Redis with a 24 h TTL. `tasks/get` is supported.

---

## 12. Persistence and caching

### 12.1 Postgres schema
```sql
CREATE TABLE services (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  slug          TEXT UNIQUE NOT NULL,
  name          TEXT NOT NULL,
  protocol      TEXT NOT NULL CHECK (protocol IN ('soap','xmlrpc')),
  source_url    TEXT NOT NULL,
  wsdl_url      TEXT,
  endpoint      TEXT NOT NULL,
  auth          JSONB,                 -- encrypted secrets (AES-GCM, key from env)
  read_only     BOOLEAN NOT NULL DEFAULT false,
  status        TEXT NOT NULL DEFAULT 'discovering',
  discovery_log JSONB,                 -- steps, warnings, timings (shown in UI)
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  discovered_at TIMESTAMPTZ
);

CREATE TABLE tools (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  service_id    UUID NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  name          TEXT UNIQUE NOT NULL,
  title         TEXT,
  description   TEXT,
  input_schema  JSONB NOT NULL,
  output_schema JSONB,
  annotations   JSONB NOT NULL DEFAULT '{}',
  binding       JSONB NOT NULL,
  xml_shape     JSONB,
  source        TEXT NOT NULL DEFAULT 'wsdl',  -- wsdl|introspection|llm|manifest
  enabled       BOOLEAN NOT NULL DEFAULT true
);

CREATE TABLE documents (                -- raw WSDL/XSD cache (rediscovery, resources)
  service_id UUID REFERENCES services(id) ON DELETE CASCADE,
  url        TEXT NOT NULL,
  body       BYTEA NOT NULL,
  sha256     TEXT NOT NULL,
  PRIMARY KEY (service_id, url)
);

CREATE TABLE call_log (
  id          BIGSERIAL PRIMARY KEY,
  tool_name   TEXT NOT NULL,
  caller      TEXT,                     -- mcp|a2a|ui
  status      TEXT NOT NULL,            -- ok|fault|error|denied
  duration_ms INT NOT NULL,
  request     JSONB,
  response    JSONB,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

### 12.2 Redis keys
| Key | Purpose | TTL |
|---|---|---|
| `ng:tools:all` | Serialized tool list for `tools/list` | until invalidated |
| `ng:tool:{name}` | ToolDef + binding + shape | until invalidated |
| `ng:events` (pubsub) | `tools_changed` fan-out to MCP sessions | — |
| `ng:a2a:task:{id}` | A2A task state | 24 h |
| `ng:rl:{key}:{tool}` | Rate-limit counters | 60 s |
| `ng:cb:{service}` | Circuit breaker state | 60 s |

---

## 13. HTTP API and haunted dashboard

### 13.1 REST admin API
```
POST   /api/services                {url, name?, auth?, readOnly?, docsUrl?}  → 202 {id}
GET    /api/services
GET    /api/services/{slug}
POST   /api/services/{slug}/rediscover
DELETE /api/services/{slug}
GET    /api/services/{slug}/tools
PATCH  /api/tools/{name}            {enabled?, description?, annotations?}
POST   /api/tools/{name}/test       {arguments}                → result + raw XML req/resp
GET    /api/services/{slug}/discovery-log   (SSE stream while discovering)
POST   /api/manifests               (YAML upload)
GET    /healthz  /metrics
```

### 13.2 Dashboard (Costume-quality UI)
- **The Graveyard** (home): each service is a tombstone. Alive services glow green, dead ones are cracked and grey. Protocol and era badges ("SOAP 1.1 · circa 2004").
- **Séance** (register): paste a URL and watch discovery stream live over SSE, styled as a Ouija board log: *"Probing ?wsdl… found 3 imports… resolved 47 types… 12 tools raised from the dead."*
- **Tool crypt:** the tool list, with the generated JSON Schema shown next to the original XSD (good for the demo).
- **Ritual tester:** a form generated from the JSON Schema. Run it to see the JSON result alongside the actual SOAP envelope sent and received.
- **Connect panel:** copy-paste snippets for Kiro `mcp.json`, Claude Desktop, and the A2A card URL.
- Theme: dark, fog CSS animation, candle flicker on loading, Creepster font for headings only (keep the body readable).

---

## 14. Security

| Threat | Mitigation |
|---|---|
| **SSRF** (registering `http://169.254.169.254`) | Resolve DNS, block private, loopback and link-local ranges by default. `NECRO_ALLOW_PRIVATE=true` only for local/demo, plus an explicit allowlist (`graveyard-*` hosts). Re-check after every redirect. |
| **XXE** | `encoding/xml` doesn't resolve external entities. Also reject any `<!DOCTYPE` with an `ENTITY` declaration. |
| **XML bombs / huge docs** | `io.LimitReader` (10 MB per doc, 50 MB total), max depth 100, import count limit |
| **Credential leakage** | Service auth encrypted at rest (AES-GCM), never returned by the API, redacted in logs and call_log |
| **Unsafe agent actions** | Per-service `readOnly` and per-tool `enabled`. Destructive tools are flagged with `destructiveHint`. Crew `PreToolUse` hook denies writes. |
| **Abuse of public demo** | Rate limit per API key. The public demo instance only allows graveyard and allowlisted public WSDLs. |
| **Prompt injection via WSDL docs** | Descriptions from `<documentation>` and LLM output are sanitized (length cap, strip control chars) and marked as untrusted in the UI |

---

## 15. Demo "graveyard" (fake legacy services)

Set up in `docker-compose.yml` so the demo never depends on flaky public endpoints.

| Service | Port | Era/flavour | Why it's interesting |
|---|---|---|---|
| **Crypt Bank** | 8001 | SOAP 1.1, **rpc/encoded**, Axis-1 style multi-ref `href` responses, `soapenc:Array` | The hardest legacy case |
| **Haunted Hotel** | 8002 | SOAP 1.2, document/literal wrapped, WCF-style `?singleWsdl` + split `xsd:import`s, enums, `choice`, inheritance | Like a real .NET enterprise service |
| **Graveyard Inventory** | 8003 | XML-RPC with introspection (Python `SimpleXMLRPCServer` + `register_introspection_functions`) | Tier-1 XML-RPC |
| **Silent Morgue** | 8004 | XML-RPC **without** introspection, plus a `docs.html` page | Shows the LLM-from-docs fallback |
| Public | — | `http://www.dneonline.com/calculator.asmx?WSDL` | Shows it works on a real-world service (if reachable) |

Suggested operations:
- Crypt Bank: `GetBalance(accountId)`, `ListTransactions(accountId, from, to)`, `Transfer(from, to, amount)` (destructive), `GetCustomer(customerId)`
- Haunted Hotel: `SearchRooms(checkIn, checkOut, roomType enum)`, `BookRoom(...)`, `CancelBooking(id)`
- Graveyard Inventory: `inv.listPlots()`, `inv.getPlot(id)`, `inv.reservePlot(id, name)`

Implementation tip: Python `spyne` produces rpc/encoded-ish and doc/literal SOAP quickly. You can also handwrite the WSDLs and serve canned XML responses from a tiny Go handler. **Spending more than half a day on the graveyard is a trap.**

---

## 16. Kiro integration (the `.kiro/` directory)

### 16.1 Steering

**`.kiro/steering/product.md`**
```markdown
# Product: Necro-Gateway
Necro-Gateway discovers legacy SOAP/WSDL and XML-RPC services and exposes their operations
as MCP tools and A2A skills. Users: platform/integration engineers at enterprises with
"dead but critical" systems. Tone: Halloween/necromancy in UI copy and log messages only;
code, APIs and errors stay professional and precise.
```

**`.kiro/steering/tech.md`**
```markdown
# Tech
- Go 1.23, chi, pgx/v5 + sqlc, go-redis/v9, slog.
- XML: encoding/xml for parsing; beevik/etree for building envelopes. Never enable entity expansion.
- MCP: modelcontextprotocol/go-sdk. JSON Schema draft 2020-12; tool inputSchema root must be type=object.
- Property-based tests: pgregory.net/rapid (NOT Hypothesis — this is a Go project). Place in *_prop_test.go.
- Table-driven unit tests; golden files in testdata/golden, update with `make golden`.
- Errors: wrap with %w; no panics in request paths.
- Every exported func has a doc comment.
```

**`.kiro/steering/structure.md`** — package map from §4 and its dependency rules (`domain` imports nothing; `discovery` → `schema`; `invoke` never imports `discovery`).

**`.kiro/steering/legacy-protocols.md`** — SOAP 1.1 vs 1.2 headers and namespaces, style/use matrix, wrapped detection rule, rpc/encoded multi-ref, XML-RPC types and fault codes (`-32601` method not found, etc.). Reference fixtures with `#[[file:testdata/wsdl/crypt-bank.wsdl]]`.

### 16.2 Specs
Create these in this order. Each spec has `requirements.md` (EARS), `design.md` and `tasks.md`.

1. **`xsd-to-jsonschema`** (pure functions with the most PBT value, so start here)
2. **`soap-discovery`**
3. **`invoker`**
4. **`mcp-a2a-surface`**
5. **`xmlrpc-discovery`**
6. **`dashboard`**

Sample EARS requirements (`soap-discovery/requirements.md`):
```markdown
### Requirement 1 — WSDL location
**User story:** As an integrator, I want to register a bare endpoint URL so that I don't need to know where the WSDL lives.
#### Acceptance criteria
1. WHEN the registered URL returns XML whose root is `definitions` or `description` THE SYSTEM SHALL treat it as the WSDL.
2. WHEN the URL is not a WSDL THE SYSTEM SHALL probe `?wsdl`, `?WSDL`, `?singleWsdl`, `.wsdl`, `?disco` in that order and accept the first valid WSDL.
3. IF no probe succeeds THEN THE SYSTEM SHALL mark the service `error` and record each attempted URL and status in `discovery_log`.

### Requirement 2 — Import resolution
1. WHEN a WSDL or XSD contains `import` or `include` with a location THE SYSTEM SHALL fetch it resolving relative URLs against the parent.
2. WHEN a document is referenced more than once THE SYSTEM SHALL fetch it exactly once.
3. IF import depth exceeds 20 or total documents exceed 200 THEN THE SYSTEM SHALL abort with a descriptive error.

### Requirement 3 — Tool generation
1. THE SYSTEM SHALL produce exactly one tool per (portType, operation) after de-duplicating SOAP 1.1/1.2 ports.
2. THE SYSTEM SHALL name tools `{slug}__{snake_case(operation)}` matching `^[a-zA-Z0-9_-]{1,64}$`, unique across the registry.
3. WHEN an operation is document/literal wrapped THE SYSTEM SHALL expose the wrapper's child elements as top-level arguments.
```

### 16.3 Property-based tests (correctness properties)

| # | Property | Spec |
|---|---|---|
| P1 | For any generated XSD complexType T and any JSON value v valid against `Map(T)`, `Marshal(v, Shape(T))` validates against T | xsd-to-jsonschema |
| P2 | For any valid v: `Unmarshal(Marshal(v)) == v` (SOAP body round-trip) | invoker |
| P3 | For any valid args: XML-RPC `Decode(Encode(args)) == args` | invoker |
| P4 | For any generated WSDL, the number of tools equals the number of unique operations, all names are unique and match the regex | soap-discovery |
| P5 | For any recursive type graph, `Map` terminates and output depth ≤ cap (uses `$ref`) | xsd-to-jsonschema |
| P6 | For any import graph (including cycles), each URL is fetched at most once | soap-discovery |
| P7 | For any fault XML (1.1/1.2/XML-RPC), the invoker returns `isError=true` and never panics | invoker |
| P8 | `required` contains exactly the elements with `minOccurs ≥ 1` | xsd-to-jsonschema |
| P9 | Tool-name sanitizer is idempotent: `San(San(x)) == San(x)` | soap-discovery |

The generators (`rapid.Custom`) build random XSD trees (sequence, choice, arrays, enums, nillable, extension) and random import graphs. **Record the first real bug PBT finds** (screenshot plus commit) for the write-up and demo.

### 16.4 Hooks
| Hook | Trigger | Action |
|---|---|---|
| **Golden Ghosts** | File saved: `testdata/wsdl/**/*.wsdl` | Run `necro discover --file` → regenerate `testdata/golden/*.json` → show diff |
| **Go Vet the Undead** | File saved: `internal/**/*.go` | `go vet ./... && go test ./<pkg>/...` |
| **Spec Sync** | Agent stop | Check `tasks.md` completion; update README "Supported features" table |
| **Raise the Dead** | Manual | `docker compose up -d graveyard` → end-to-end smoke test via MCP client script |
| **Schema Guard** | File saved: `internal/schema/**` | Run property tests P1, P5 and P8 only (fast feedback) |

### 16.5 MCP in Kiro (dogfooding)
**`.kiro/settings/mcp.json`**
```json
{
  "mcpServers": {
    "necro-gateway": {
      "command": "./bin/necro",
      "args": ["mcp", "--stdio"],
      "env": { "NECRO_DB_URL": "postgres://necro:necro@localhost:5432/necro?sslmode=disable",
               "NECRO_ALLOW_PRIVATE": "true" }
    },
    "fetch": { "command": "uvx", "args": ["mcp-server-fetch"] }
  }
}
```
Kiro uses Necro-Gateway to test Necro-Gateway, for example by asking the agent to call `crypt_bank__get_balance` after implementing rpc/encoded support.

### 16.6 Custom agents
- **`wsdl-archaeologist`**: read-only file tools plus `necro-gateway` MCP. Steering: `legacy-protocols.md`. Job: explain a WSDL, list quirks, propose fixture cases.
- **`spec-reviewer`**: reads `.kiro/specs/**` and the diff, and reports any acceptance criterion without a test.

### 16.7 Kiro Power — `power/`
Bundles: the MCP server config (`necro mcp --stdio`), the `legacy-protocols.md` steering, and the "Raise the Dead" hook. It activates on keywords like **SOAP, WSDL, XML-RPC, legacy service, ASMX, WCF**. Any Kiro user can then say *"connect to this ASMX endpoint"*.

### 16.8 Kiro Crew bot — `crew/` (Best Kiro Crew App bonus)
- A Discord or Slack channel bot, the **"Necromancer"**, backed by a Crew agent using the Necro-Gateway MCP.
- `PreToolUse` hook with matcher `*__transfer|*__book_*|*__cancel_*|*__delete_*` runs `crew/guard.sh`, which exits `2` (deny) unless the user has the role `#high-priest`.
- `AgentSpawn` hook loads a "legacy-ops" skill.
- Demo: in the channel, *"@Necromancer what's the balance on account 666 in Crypt Bank?"*

### 16.9 Kiro usage write-up (for submission)
A section per feature: Steering → Specs (with screenshots of EARS and tasks) → PBT (the bug it found) → Hooks → MCP dogfooding → Custom agents → Power → Crew. Include rough numbers, e.g. *"6 specs, 74 tasks, 9 properties, ~1,000 generated cases per run, 3 real bugs caught"*.

---

## 17. Testing strategy

| Layer | What | Tooling |
|---|---|---|
| Unit | QName resolution, locator probes, envelope builders, fault parsers | table tests |
| Property | P1–P9 | `rapid` |
| Golden | Each `testdata/wsdl/*.wsdl` → expected tools JSON | `make golden` |
| Integration | Discovery and invoke against the graveyard containers | `testcontainers-go` or `docker compose` in CI |
| MCP conformance | `tools/list`, `tools/call`, list_changed | MCP Inspector (`npx @modelcontextprotocol/inspector`) + Go client test |
| A2A | Card schema, `message/send` round-trip | Go client test |
| E2E demo script | Register → list → call through stdio MCP | `scripts/e2e.sh` (used by the "Raise the Dead" hook) |

CI: GitHub Actions running `go vet`, `staticcheck`, unit + property tests (`-rapid.checks=500`), and an integration job with compose.

---

## 18. Deployment

```
Fly.io app "necro-gateway"
 ├─ necro (Go binary; serve: UI + REST + MCP HTTP + A2A)   :8080
 ├─ Postgres (Fly Postgres or Neon)
 ├─ Redis (Upstash)
 └─ graveyard (separate Fly app or same machine via process groups) on private network
```
- Env: `NECRO_DB_URL`, `NECRO_REDIS_URL`, `NECRO_SECRET_KEY`, `NECRO_LLM_PROVIDER`, `NECRO_LLM_API_KEY`, `NECRO_ALLOW_HOSTS=graveyard.internal,www.dneonline.com`
- Public URLs to give judges:
  - Dashboard: `https://necro-gateway.fly.dev`
  - MCP: `https://necro-gateway.fly.dev/mcp` (demo bearer token in the submission)
  - A2A card: `https://necro-gateway.fly.dev/.well-known/agent-card.json`
- `Dockerfile`: multi-stage, `golang:1.23` build → `gcr.io/distroless/static` runtime.
- Local: `make up` runs `docker compose up` (gateway + pg + redis + graveyard).

---

## 19. Day-by-day implementation plan

Today is **Mon Nov 23**. The submission is due **Dec 4 2:00 PM PT (Dec 5 03:30 IST)**. Plan to submit on **Dec 4 by 22:00 IST** to leave a buffer.

| Day | Date | Focus | Done when |
|---|---|---|---|
| 0 | Mon Nov 23 (night) | Repo, MIT license, `.kiro/steering/*`, skeleton packages, compose with pg + redis | `make up` works; first commit includes `.kiro/` |
| 1 | Tue Nov 24 | **Spec: xsd-to-jsonschema** → Kiro tasks → mapper + PBT (P1, P5, P8) | Golden tests pass for calculator + 2 fixtures |
| 2 | Wed Nov 25 | **Spec: soap-discovery** → locator, resolver, QName, WSDL 1.1 walker, wrapped detection | `necro discover <calculator url>` prints tools |
| 3 | Thu Nov 26 | Graveyard: Crypt Bank (rpc/encoded) + Haunted Hotel (doc/lit, split imports) | Both discovered correctly; P4, P6 pass |
| 4 | Fri Nov 27 | **Spec: invoker** → SOAP envelopes (doc/lit, rpc/lit, rpc/enc), response + fault parsing, multi-ref | Calling `crypt_bank__get_balance` returns JSON; P2, P7 pass |
| 5 | Sat Nov 28 | **Spec: mcp-a2a-surface** → MCP stdio + HTTP, meta-tools, list_changed; Kiro `mcp.json` dogfooding | Kiro calls the graveyard through MCP 🎉 (record a clip) |
| 6 | Sun Nov 29 | A2A card + `message/send` (structured + LLM router); registry + Postgres + Redis cache | A2A round-trip test passes |
| 7 | Mon Nov 30 | **Spec: xmlrpc-discovery** → introspection, codec (P3), LLM-from-docs, YAML manifest; Graveyard Inventory + Silent Morgue | All 4 graveyard services alive |
| 8 | Tue Dec 1 | **Spec: dashboard** → Graveyard view, Séance SSE log, tool tester with raw XML, connect panel, haunted theme | UI demo-ready |
| 9 | Wed Dec 2 | Security pass (SSRF, limits, secrets), Power bundle, Crew bot + guard hook, deploy to Fly.io | Public URL works end-to-end |
| 10 | Thu Dec 3 | Polish, README, Kiro write-up, record **demo video (<3 min)**, blog post draft | Video on YouTube (public) |
| 11 | Fri Dec 4 | Final QA from a clean clone, publish blog + social post (#KiroweenHackathon26), **submit on Devpost** | Submitted ✅ by 22:00 IST |

**Cut list if behind** (in order): WSDL 2.0 → Silent Morgue LLM fallback → A2A NL router (keep the structured path) → Crew bot → resources/prompts → fancy UI animations.

### Demo video script (≤ 2:50)
1. **0:00–0:20 Hook:** "Billions in transactions still run on SOAP services nobody dares touch. AI agents can't talk to them… until now."
2. **0:20–0:50 Séance:** paste the Crypt Bank URL into the dashboard and watch the live discovery log. 12 tools appear, with the XSD and JSON Schema side by side.
3. **0:50–1:30 Kiro dogfooding:** in Kiro chat, "What's the balance of account 666, and list its last transactions?" Kiro calls the MCP tools and the answer arrives, with the raw 1998 SOAP envelope shown in the tester.
4. **1:30–1:55 XML-RPC + LLM fallback:** Silent Morgue has no introspection. Docs are read, tools generated (marked "AI-raised").
5. **1:55–2:15 A2A + Crew:** the Discord Necromancer answers. A transfer is **denied** by the PreToolUse guard.
6. **2:15–2:40 How Kiro built it:** quick montage of specs → tasks → the property test that caught a recursive-XSD bug → hooks.
7. **2:40–2:50 Close:** "Necro-Gateway. Don't migrate the dead — raise them."

---

## 20. Submission checklist

- [ ] Public **GitHub** repo (not GitLab/Bitbucket) with a detectable OSS license (MIT/Apache-2.0)
- [ ] `/.kiro/` at repo root, committed, **not** in `.gitignore`
- [ ] All source code + setup instructions in README (`make up`, `necro mcp --stdio`)
- [ ] Working app URL + demo credentials or token for judges
- [ ] Text description of features
- [ ] Demo video **< 3 min**, public on **YouTube**
- [ ] Kiro usage write-up (steering, specs, PBT, hooks, MCP, agents, Power, Crew)
- [ ] Category selected: **Frankenstein**
- [ ] Bonus: Startup (founder confirmation + LinkedIn + startup website/landing page)
- [ ] Bonus: Kiro Crew (public GitHub URL to `crew/` + feature description)
- [ ] Bonus: Blog post (dev.to/Medium, states it was written for Kiroween 2026)
- [ ] Bonus: Social post starting with **#KiroweenHackathon26**, URL added
- [ ] Repo created after Oct 30, 2026 (fresh project)
- [ ] Final check from a clean clone on a fresh machine or container

---

## 21. Risks and mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| rpc/encoded + multi-ref is a rabbit hole | High | Support only what Crypt Bank needs; golden-test it; leave the rest out of scope |
| Public WSDLs are down during judging | Medium | Graveyard runs alongside the deployed app; demo doesn't depend on the internet |
| XSD edge cases explode (substitutionGroup, redefine) | Medium | Fall back to `{}` schema + raw XML passthrough; never fail the whole service for one type |
| LLM cost or latency | Low | LLM optional; cache outputs; small model for descriptions |
| Kiro credits run out | Medium | Spend credits on spec/task execution and PBT; write boilerplate by hand |
| Time | High | Strict cut list (§19); UI polish only on Day 8 |

---

## 22. Stretch goals
- **More corpses:** REST-from-WADL, OData v2, CORBA IDL, Java RMI via a sidecar.
- **Reverse séance:** expose a modern MCP server *as* a SOAP service, for legacy clients calling AI.
- **Contract drift detection:** periodic rediscovery, diff of WSDL hashes, alert when the tool schema changes.
- **Recorded traffic → schema:** proxy mode that learns XML-RPC schemas from live calls.
- **Multi-tenant SaaS:** workspaces, SSO, and per-tool RBAC (the startup path).

---

*Don't migrate the dead — raise them.* 🕯️
