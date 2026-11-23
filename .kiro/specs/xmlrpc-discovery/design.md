# Design — XML-RPC discovery
Tier 1 `xmlrpc.Introspect` · Tier 2 `llm.ExtractMethods` / `xmlrpc.ParseDocs` · Tier 3 `xmlrpc.ParseManifest`. Detection POSTs `system.listMethods`; any `<methodResponse>` (even a fault) identifies XML-RPC.
