# Requirements — MCP and A2A surface
### Requirement 1 — MCP
1. THE SYSTEM SHALL serve MCP over stdio and Streamable HTTP (`POST /mcp`, `POST /mcp/{slug}`, SSE `GET /mcp`).
2. WHEN tools change THE SYSTEM SHALL emit `notifications/tools/list_changed`.
3. WHEN arguments violate the tool's JSON Schema THE SYSTEM SHALL return `isError: true` without calling the legacy service.
4. THE SYSTEM SHALL expose meta-tools `necro__register_service`, `necro__list_services`, `necro__rediscover`.
5. WHERE API keys are configured THE SYSTEM SHALL require a bearer token on HTTP.
### Requirement 2 — A2A
1. THE SYSTEM SHALL serve `/.well-known/agent-card.json` with one skill per service.
2. WHEN `message/send` carries a data part `{tool, arguments}` THE SYSTEM SHALL invoke it and return a completed Task with an artifact.
3. WHEN it carries only text THE SYSTEM SHALL route through the LLM if configured, else explain how to send a structured call.
4. `tasks/get` SHALL return stored tasks for 24 h.
