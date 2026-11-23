# Requirements — XML-RPC discovery
1. WHEN `system.listMethods` succeeds THE SYSTEM SHALL create a tool per non-system method using `methodSignature` and `methodHelp` (batched via `system.multicall` when available).
2. WHEN a signature is `undef` or unavailable THE SYSTEM SHALL accept a positional `args` array.
3. WHEN several signatures exist THE SYSTEM SHALL emit `oneOf`.
4. IF introspection is unavailable AND documentation is supplied THEN THE SYSTEM SHALL extract methods (LLM when configured, deterministic parser otherwise) and mark tools `source: llm|docs`.
5. WHERE a YAML manifest is supplied THE SYSTEM SHALL use it and mark tools `source: manifest`.
