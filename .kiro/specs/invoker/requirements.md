# Requirements — Invoker
### Requirement 1 — SOAP requests
1. THE SYSTEM SHALL build SOAP 1.1 (`text/xml` + `SOAPAction`) and 1.2 (`application/soap+xml; action=`) envelopes.
2. THE SYSTEM SHALL emit children in XSD sequence order regardless of JSON key order.
3. WHEN use is `encoded` THE SYSTEM SHALL add `xsi:type` to values and `soapenc:arrayType` to arrays.
4. WHEN auth is `wsse` THE SYSTEM SHALL add a WS-Security UsernameToken header.
### Requirement 2 — Responses
1. WHEN the body contains a Fault (1.1, 1.2 or XML-RPC) THE SYSTEM SHALL return an error result and never panic. *(P7)*
2. WHEN a response uses `href="#id"` multi-refs THE SYSTEM SHALL resolve them.
3. THE SYSTEM SHALL coerce values by output shape (ints, booleans, doubles, arrays) and keep unmapped data under its element name.
4. FOR ALL valid values `Unmarshal(Marshal(v)) == v`. *(P2)*
### Requirement 3 — XML-RPC
1. FOR ALL valid arguments `Decode(Encode(args)) == args`. *(P3)*
2. WHEN the schema says `date-time` THE SYSTEM SHALL emit `dateTime.iso8601`.
### Requirement 4 — Resilience
1. Read-only tools SHALL be retried twice with backoff; others never.
2. AFTER 5 consecutive transport failures THE SYSTEM SHALL open a circuit and mark the service `dead` for 60 s.
