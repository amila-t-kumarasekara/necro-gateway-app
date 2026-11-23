# Design — XSD → JSON Schema
- `internal/schema/xsd.go` parses `<xsd:schema>` nodes into a model (`Element`, `ComplexType`, `SimpleType`, `Group`) indexed by target namespace (`Set`). Chameleon includes inherit the including namespace.
- `internal/schema/mapper.go` — `Mapper` is single-use per tool: it owns `$defs`, a recursion stack and warnings. `ForMessage` implements wrapped/bare/rpc message mapping and returns `(schema, shape, wrapped)`.
- Named complex types are inlined; if one is revisited while on the stack it becomes `$ref #/$defs/Name` and its definition is hoisted. Inline depth is capped at 8.
- `finish()` guarantees an object root (inlining a recursive root `$ref`; wrapping non-objects in `{value}`).
- Shapes for recursive back-edges degrade to `any` (generic JSON→XML), never infinite trees.
