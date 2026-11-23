# Tasks
- [x] 1. Parse XSD model (elements, complex/simple types, groups, attribute groups, soapenc arrays)
- [x] 2. Builtin type table + facets (enum/pattern/length/bounds/list/union)
- [x] 3. Complex content: sequence/all/choice, extension chain, simpleContent `#text`, attributes `@name`
- [x] 4. Recursion guard with `$defs`/`$ref` and depth cap
- [x] 5. XML shape tree
- [x] 6. Message mapping: document wrapped/bare, rpc
- [x] 7. Property tests P5 (termination) and P8 (required == minOccurs≥1) — `internal/schema/mapper_test.go`
- [x] 8. Golden snapshots: calculator, crypt-bank (rpc/encoded), recursive — `make golden`
- [ ] 9. substitutionGroup / xsd:redefine semantics (currently best-effort: treated as plain declarations)
