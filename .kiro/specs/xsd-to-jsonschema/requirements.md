# Requirements — XSD → JSON Schema
### Requirement 1 — Type mapping
**User story:** As an agent author, I want accurate JSON Schemas so that models send valid arguments.
1. THE SYSTEM SHALL map XSD builtins per the table in NECRO-GATEWAY.md §8 (decimal → pattern-constrained string, dateTime → `format: date-time`, unsigned/byte → bounded integers).
2. WHEN an element has `minOccurs="0"` THE SYSTEM SHALL omit it from `required`; WHEN `minOccurs>=1` THE SYSTEM SHALL include it. *(P8)*
3. WHEN `maxOccurs>1` or `unbounded` THE SYSTEM SHALL emit an array with `minItems`/`maxItems`.
4. WHEN `nillable="true"` THE SYSTEM SHALL allow `null`.
5. WHEN a simpleType restricts with enumerations/patterns/lengths/bounds THE SYSTEM SHALL emit the equivalent JSON Schema keywords.
### Requirement 2 — Structure
1. WHEN a complexType extends a base THE SYSTEM SHALL list base properties first (inheritance chain).
2. WHEN a model group is a `choice` THE SYSTEM SHALL emit a `oneOf` of single-property `required` alternatives.
3. WHEN a type is `soapenc:Array` THE SYSTEM SHALL emit an array of the declared item type.
4. THE SYSTEM SHALL root every tool `inputSchema` at `type: object`.
### Requirement 3 — Recursion
1. WHEN a type references itself directly or indirectly THE SYSTEM SHALL terminate and emit `$ref` into `$defs`. *(P5)*
2. IF a type cannot be resolved THEN THE SYSTEM SHALL fall back to `{}` and record a warning rather than failing the service.
### Requirement 4 — XML shape
1. THE SYSTEM SHALL produce an ordered XML shape tree (names, namespaces, attributes, arrays) alongside every schema so that marshalling honours `xsd:sequence` order.
