# Requirements — SOAP discovery
### Requirement 1 — WSDL location
**User story:** As an integrator, I want to register a bare endpoint URL so that I don't need to know where the WSDL lives.
1. WHEN the registered URL returns XML whose root is `definitions` or `description` THE SYSTEM SHALL treat it as the WSDL.
2. WHEN the URL is not a WSDL THE SYSTEM SHALL probe `?wsdl`, `?WSDL`, `?singleWsdl`, `.wsdl`, `?disco` in that order and accept the first valid WSDL.
3. IF no probe succeeds THEN THE SYSTEM SHALL mark the service `error` and record each attempted URL and status in the discovery log.
### Requirement 2 — Import resolution
1. WHEN a WSDL or XSD contains `import` or `include` with a location THE SYSTEM SHALL fetch it resolving relative URLs against the parent.
2. WHEN a document is referenced more than once THE SYSTEM SHALL fetch it exactly once. *(P6)*
3. IF import depth exceeds 20 or total documents exceed 200 THEN THE SYSTEM SHALL abort with a descriptive error.
### Requirement 3 — Tool generation
1. THE SYSTEM SHALL produce exactly one tool per (portType, operation) after de-duplicating SOAP 1.1/1.2 ports, preferring 1.1. *(P4)*
2. THE SYSTEM SHALL name tools `{slug}__{snake_case(operation)}` matching `^[a-zA-Z0-9_-]{1,64}$`, unique across the registry. *(P4, P9)*
3. WHEN an operation is document/literal wrapped THE SYSTEM SHALL expose the wrapper's child elements as top-level arguments.
4. THE SYSTEM SHALL treat `<documentation>` text as untrusted (length cap, control characters stripped).
### Requirement 4 — Safety
1. THE SYSTEM SHALL reject documents containing `<!DOCTYPE` with `ENTITY` declarations and limit size (10 MB/doc, 50 MB total) and depth (100).
