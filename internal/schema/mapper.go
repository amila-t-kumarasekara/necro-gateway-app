package schema

import (
	"fmt"
	"strconv"
	"strings"

	"necro-gateway/internal/domain"
	"necro-gateway/internal/xmlx"
)

// MaxInlineDepth caps how deeply named types are inlined before an $ref or a
// permissive schema is emitted instead.
const MaxInlineDepth = 8

// JS is a JSON Schema fragment.
type JS = map[string]any

// Mapper converts XSD constructs to JSON Schema plus XML shapes. A Mapper is
// single-use per tool because it accumulates $defs.
type Mapper struct {
	set       *Set
	Defs      map[string]any
	Warnings  []string
	stack     map[domain.QName]bool
	recursive map[domain.QName]bool
	depth     int
}

// NewMapper creates a mapper over a schema set.
func NewMapper(set *Set) *Mapper {
	return &Mapper{set: set, Defs: map[string]any{}, stack: map[domain.QName]bool{}, recursive: map[domain.QName]bool{}}
}

func (m *Mapper) warn(f string, a ...any) { m.Warnings = append(m.Warnings, fmt.Sprintf(f, a...)) }

// MessagePart is a WSDL message part.
type MessagePart struct {
	Name    string
	Element *domain.QName
	Type    *domain.QName
}

// ForMessage maps a WSDL message to an object schema and shape. For
// document-style messages whose single element part matches the operation
// name (or name+"Response") the wrapper is unwrapped and wrapped is true.
func (m *Mapper) ForMessage(parts []MessagePart, style, opName string) (JS, *domain.XMLShape, bool) {
	props := JS{}
	var required []string
	root := &domain.XMLShape{Kind: domain.KindComplex}
	if style != "rpc" && len(parts) == 1 && parts[0].Element != nil {
		el := m.set.element(*parts[0].Element)
		l := parts[0].Element.Local
		if el != nil && (strings.EqualFold(l, opName) || strings.EqualFold(l, opName+"Response")) {
			js, sh := m.element(el)
			if sh.Kind == domain.KindComplex {
				return m.finish(js), sh, true
			}
		}
	}
	for _, p := range parts {
		var js JS
		var sh *domain.XMLShape
		switch {
		case p.Element != nil:
			el := m.set.element(*p.Element)
			if el == nil {
				m.warn("element %s not found", p.Element.Local)
				js, sh = JS{}, &domain.XMLShape{Kind: domain.KindAny, Name: *p.Element}
			} else {
				js, sh = m.element(el)
			}
		case p.Type != nil:
			js, sh = m.typeRef(*p.Type)
			sh = cloneShape(sh)
			sh.Name = domain.QName{Local: p.Name}
			sh.Key = p.Name
		default:
			js, sh = JS{}, &domain.XMLShape{Kind: domain.KindAny, Name: domain.QName{Local: p.Name}}
		}
		key := sh.JSONKey()
		props[key] = js
		root.Children = append(root.Children, sh)
		required = append(required, key)
	}
	out := JS{"type": "object", "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return m.finish(out), root, false
}

// ForElement maps a global element.
func (m *Mapper) ForElement(q domain.QName) (JS, *domain.XMLShape, error) {
	el := m.set.element(q)
	if el == nil {
		return nil, nil, fmt.Errorf("element {%s}%s not found", q.Space, q.Local)
	}
	js, sh := m.element(el)
	return m.finish(js), sh, nil
}

// ForType maps a global type.
func (m *Mapper) ForType(q domain.QName) JS {
	js, _ := m.typeRef(q)
	return m.finish(js)
}

// finish ensures an object root and attaches $defs.
func (m *Mapper) finish(js JS) JS {
	if js == nil {
		js = JS{}
	}
	// A recursive root type comes back as a bare $ref; inline its definition so
	// the root stays an object schema (the def still refers to itself via $defs).
	if ref, ok := js["$ref"].(string); ok {
		if def, ok := m.Defs[strings.TrimPrefix(ref, "#/$defs/")].(JS); ok {
			js = copyJS(def)
		}
	}
	if t, _ := js["type"].(string); t != "object" {
		js = JS{"type": "object", "properties": JS{"value": js}}
	}
	if len(m.Defs) > 0 {
		js["$defs"] = m.Defs
	}
	return js
}

func cloneShape(s *domain.XMLShape) *domain.XMLShape {
	c := *s
	return &c
}

func (m *Mapper) element(e *Element) (JS, *domain.XMLShape) {
	min, max := e.Min, e.Max
	if e.Ref != nil {
		re := m.set.element(*e.Ref)
		if re == nil {
			m.warn("element ref %s not found", e.Ref.Local)
			return JS{}, &domain.XMLShape{Kind: domain.KindAny, Name: *e.Ref, Qualified: true}
		}
		cp := *re
		e = &cp
		e.Min, e.Max = min, max
	}
	ns := ""
	if e.Qual && e.Schema != nil {
		ns = e.Schema.TNS
	}
	var js JS
	var sh *domain.XMLShape
	switch {
	case e.Complex != nil:
		js, sh = m.complexInline(e.Complex)
	case e.Simple != nil:
		var xt domain.QName
		js, xt = m.simple(e.Simple)
		sh = &domain.XMLShape{Kind: domain.KindSimple, XSDType: xt}
	case e.Type != nil:
		js, sh = m.typeRef(*e.Type)
		sh = cloneShape(sh)
	default:
		js, sh = JS{}, &domain.XMLShape{Kind: domain.KindAny}
	}
	sh.Name = domain.QName{Space: ns, Local: e.Name}
	sh.Qualified = e.Qual
	sh.Key = ""
	if e.Doc != "" {
		js = withDesc(js, e.Doc)
	}
	if e.Nillable {
		sh.Nillable = true
		if t, ok := js["type"].(string); ok {
			js = copyJS(js)
			js["type"] = []any{t, "null"}
		} else if len(js) > 0 {
			js = JS{"anyOf": []any{js, JS{"type": "null"}}}
		}
	}
	if e.Max != 1 {
		arr := JS{"type": "array", "items": js}
		if e.Min > 0 {
			arr["minItems"] = e.Min
		}
		if e.Max > 1 {
			arr["maxItems"] = e.Max
		}
		inner := cloneShape(sh)
		sh = &domain.XMLShape{Name: sh.Name, Qualified: sh.Qualified, Kind: domain.KindArray, Item: inner}
		js = arr
	}
	return js, sh
}

func withDesc(js JS, d string) JS {
	if _, ok := js["$ref"]; ok {
		return js
	}
	js = copyJS(js)
	if _, has := js["description"]; !has {
		if len(d) > 300 {
			d = d[:300]
		}
		js["description"] = d
	}
	return js
}

func copyJS(js JS) JS {
	o := make(JS, len(js)+1)
	for k, v := range js {
		o[k] = v
	}
	return o
}

func defName(q domain.QName) string {
	r := strings.NewReplacer("/", "_", ":", "_", ".", "_", "#", "_", "-", "_")
	_ = r
	return q.Local
}

// typeRef maps a QName type reference.
func (m *Mapper) typeRef(q domain.QName) (JS, *domain.XMLShape) {
	if q.Space == xmlx.NSXSD || q.Space == xmlx.NSSoapEnc {
		switch q.Local {
		case "anyType", "anySimpleType", "ur-type":
			return JS{}, &domain.XMLShape{Kind: domain.KindAny}
		case "Array":
			if q.Space == xmlx.NSSoapEnc {
				return JS{"type": "array"}, &domain.XMLShape{Kind: domain.KindArray, SoapArray: true,
					Item: &domain.XMLShape{Kind: domain.KindAny, Name: domain.QName{Local: "item"}}}
			}
		}
		return builtin(q.Local), &domain.XMLShape{Kind: domain.KindSimple, XSDType: domain.QName{Space: xmlx.NSXSD, Local: q.Local}}
	}
	if ct := m.set.complexType(q); ct != nil {
		return m.namedComplex(q, ct)
	}
	if st := m.set.simpleType(q); st != nil {
		js, xt := m.simple(st)
		return js, &domain.XMLShape{Kind: domain.KindSimple, XSDType: xt}
	}
	m.warn("type {%s}%s not found; treating as any", q.Space, q.Local)
	return JS{}, &domain.XMLShape{Kind: domain.KindAny}
}

func (m *Mapper) namedComplex(q domain.QName, ct *ComplexType) (JS, *domain.XMLShape) {
	if m.stack[q] {
		m.recursive[q] = true
		return JS{"$ref": "#/$defs/" + defName(q)}, &domain.XMLShape{Kind: domain.KindAny, XSDType: q}
	}
	if m.depth >= MaxInlineDepth {
		m.warn("depth cap reached at %s", q.Local)
		return JS{}, &domain.XMLShape{Kind: domain.KindAny, XSDType: q}
	}
	m.stack[q] = true
	m.depth++
	js, sh := m.complexInline(ct)
	m.depth--
	delete(m.stack, q)
	sh.XSDType = q
	if m.recursive[q] {
		m.Defs[defName(q)] = js
		return JS{"$ref": "#/$defs/" + defName(q)}, sh
	}
	return js, sh
}

type objB struct {
	props    JS
	required []string
	oneOf    []any
}

func (o *objB) schema() JS {
	if o.props == nil {
		o.props = JS{}
	}
	js := JS{"type": "object", "properties": o.props}
	if len(o.required) > 0 {
		js["required"] = dedupe(o.required)
	}
	switch len(o.oneOf) {
	case 0:
	case 1:
		js["oneOf"] = o.oneOf[0].(JS)["oneOf"]
	default:
		js["allOf"] = o.oneOf
	}
	return js
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (m *Mapper) complexInline(ct *ComplexType) (JS, *domain.XMLShape) {
	if ct.ArrayItem != nil {
		ij, ish := m.typeRef(*ct.ArrayItem)
		ish = cloneShape(ish)
		ish.Name = domain.QName{Local: "item"}
		return JS{"type": "array", "items": ij}, &domain.XMLShape{Kind: domain.KindArray, SoapArray: true, Item: ish}
	}
	ob := &objB{props: JS{}}
	children := m.complexBody(ct, ob, map[*ComplexType]bool{})
	return ob.schema(), &domain.XMLShape{Kind: domain.KindComplex, Children: children}
}

func (m *Mapper) complexBody(ct *ComplexType, ob *objB, seen map[*ComplexType]bool) []*domain.XMLShape {
	if seen[ct] {
		return nil
	}
	seen[ct] = true
	var children []*domain.XMLShape
	if ct.Base != nil {
		switch {
		case ct.SimpleContent:
			js, sh := m.typeRef(*ct.Base)
			ob.props["#text"] = js
			children = append(children, &domain.XMLShape{Kind: domain.KindSimple, Name: domain.QName{Local: "#text"}, Key: "#text", XSDType: sh.XSDType})
		case ct.Derivation == "extension":
			if base := m.set.complexType(*ct.Base); base != nil {
				children = append(children, m.complexBody(base, ob, seen)...)
			} else if ct.Base.Space != xmlx.NSXSD {
				m.warn("base type %s not found", ct.Base.Local)
			}
		}
	}
	if ct.Content != nil {
		children = append(children, m.group(ct.Content, ob, true)...)
	}
	attrs := append([]*Attribute{}, ct.Attrs...)
	for _, g := range ct.AttrGroups {
		attrs = append(attrs, m.set.attrGroup(g)...)
	}
	for _, a := range attrs {
		var js JS
		var xt domain.QName
		switch {
		case a.Simple != nil:
			js, xt = m.simple(a.Simple)
		case a.Type != nil:
			var sh *domain.XMLShape
			js, sh = m.typeRef(*a.Type)
			xt = sh.XSDType
		default:
			js = JS{"type": "string"}
		}
		key := "@" + a.Name
		ob.props[key] = js
		if a.Required {
			ob.required = append(ob.required, key)
		}
		children = append(children, &domain.XMLShape{Kind: domain.KindSimple, Name: domain.QName{Local: a.Name}, Attr: true, XSDType: xt})
	}
	return children
}

func (m *Mapper) group(g *Group, ob *objB, req bool) []*domain.XMLShape {
	if g.Ref != nil {
		rg := m.set.group(*g.Ref)
		if rg == nil {
			m.warn("group %s not found", g.Ref.Local)
			return nil
		}
		cp := *rg
		cp.Min, cp.Max = g.Min, g.Max
		g = &cp
	}
	var out []*domain.XMLShape
	isChoice := g.Kind == "choice"
	nowReq := req && g.Min >= 1 && !isChoice
	var alts []string
	for _, it := range g.Items {
		switch {
		case it.Elem != nil:
			js, sh := m.element(it.Elem)
			key := sh.JSONKey()
			ob.props[key] = js
			out = append(out, sh)
			if isChoice {
				alts = append(alts, key)
			} else if nowReq && it.Elem.Min >= 1 {
				ob.required = append(ob.required, key)
			}
		case it.Group != nil:
			sub := &objB{props: ob.props}
			out = append(out, m.group(it.Group, sub, nowReq)...)
			ob.required = append(ob.required, sub.required...)
			ob.oneOf = append(ob.oneOf, sub.oneOf...)
			if isChoice {
				// nested groups inside a choice are alternatives we do not constrain
			}
		}
	}
	if isChoice && req && g.Min >= 1 && g.Max == 1 && len(alts) > 1 {
		var one []any
		for _, k := range alts {
			one = append(one, JS{"required": []string{k}})
		}
		ob.oneOf = append(ob.oneOf, JS{"oneOf": one})
	}
	return out
}

// simple maps a simpleType and returns its root builtin XSD type.
func (m *Mapper) simple(st *SimpleType) (JS, domain.QName) {
	return m.simpleDepth(st, 0)
}

func (m *Mapper) simpleDepth(st *SimpleType, d int) (JS, domain.QName) {
	str := domain.QName{Space: xmlx.NSXSD, Local: "string"}
	if d > 20 {
		return JS{"type": "string"}, str
	}
	switch {
	case st.ListItem != nil || st.ListIn != nil:
		var ij JS = JS{"type": "string"}
		if st.ListIn != nil {
			ij, _ = m.simpleDepth(st.ListIn, d+1)
		} else if st.ListItem != nil {
			ij, _ = m.typeRef(*st.ListItem)
		}
		return JS{"type": "array", "items": ij}, domain.QName{Space: xmlx.NSXSD, Local: "#list"}
	case len(st.Union) > 0 || len(st.UnionQ) > 0:
		var any_ []any
		for _, u := range st.Union {
			j, _ := m.simpleDepth(u, d+1)
			any_ = append(any_, j)
		}
		for _, q := range st.UnionQ {
			j, _ := m.typeRef(q)
			any_ = append(any_, j)
		}
		return JS{"anyOf": any_}, str
	}
	var js JS
	xt := str
	switch {
	case st.Inline != nil:
		js, xt = m.simpleDepth(st.Inline, d+1)
	case st.Base != nil:
		b := *st.Base
		if b.Space == xmlx.NSXSD || b.Space == xmlx.NSSoapEnc {
			js = builtin(b.Local)
			xt = domain.QName{Space: xmlx.NSXSD, Local: b.Local}
		} else if bs := m.set.simpleType(b); bs != nil {
			js, xt = m.simpleDepth(bs, d+1)
		} else {
			js = JS{"type": "string"}
		}
	default:
		js = JS{"type": "string"}
	}
	js = copyJS(js)
	typ, _ := js["type"].(string)
	if len(st.Enum) > 0 {
		var vals []any
		for _, v := range st.Enum {
			vals = append(vals, coerceLiteral(v, typ))
		}
		js["enum"] = vals
	}
	if st.Pattern != "" {
		js["pattern"] = st.Pattern
	}
	if typ == "string" {
		if st.MinLen != nil {
			js["minLength"] = *st.MinLen
		}
		if st.MaxLen != nil {
			js["maxLength"] = *st.MaxLen
		}
		if st.Len != nil {
			js["minLength"], js["maxLength"] = *st.Len, *st.Len
		}
	}
	if typ == "integer" || typ == "number" {
		setNum(js, "minimum", st.MinInc, typ)
		setNum(js, "maximum", st.MaxInc, typ)
		setNum(js, "exclusiveMinimum", st.MinExc, typ)
		setNum(js, "exclusiveMaximum", st.MaxExc, typ)
	}
	return js, xt
}

func setNum(js JS, k, v, typ string) {
	if v == "" {
		return
	}
	if typ == "integer" {
		if i, err := strconv.ParseInt(v, 10, 64); err == nil {
			js[k] = i
			return
		}
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		js[k] = f
	}
}

func coerceLiteral(v, typ string) any {
	switch typ {
	case "integer":
		if i, err := strconv.ParseInt(v, 10, 64); err == nil {
			return i
		}
	case "number":
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	case "boolean":
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return v
}

// builtin maps a builtin XSD (or SOAP-encoding) type name to JSON Schema.
func builtin(local string) JS {
	switch local {
	case "string", "normalizedString", "token", "anyURI", "QName", "NCName", "Name", "ID", "IDREF", "language",
		"NMTOKEN", "gYear", "gMonth", "gDay", "gYearMonth", "gMonthDay", "NOTATION", "entity", "ENTITY":
		return JS{"type": "string"}
	case "dateTime":
		return JS{"type": "string", "format": "date-time"}
	case "date":
		return JS{"type": "string", "format": "date"}
	case "time":
		return JS{"type": "string", "format": "time"}
	case "duration":
		return JS{"type": "string", "format": "duration"}
	case "int", "integer", "long":
		return JS{"type": "integer"}
	case "short":
		return JS{"type": "integer", "minimum": -32768, "maximum": 32767}
	case "byte":
		return JS{"type": "integer", "minimum": -128, "maximum": 127}
	case "unsignedByte":
		return JS{"type": "integer", "minimum": 0, "maximum": 255}
	case "unsignedShort":
		return JS{"type": "integer", "minimum": 0, "maximum": 65535}
	case "unsignedInt":
		return JS{"type": "integer", "minimum": 0, "maximum": 4294967295}
	case "unsignedLong", "nonNegativeInteger":
		return JS{"type": "integer", "minimum": 0}
	case "positiveInteger":
		return JS{"type": "integer", "minimum": 1}
	case "nonPositiveInteger":
		return JS{"type": "integer", "maximum": 0}
	case "negativeInteger":
		return JS{"type": "integer", "maximum": -1}
	case "decimal":
		return JS{"type": "string", "pattern": `^-?\d+(\.\d+)?$`}
	case "float", "double":
		return JS{"type": "number"}
	case "boolean":
		return JS{"type": "boolean"}
	case "base64Binary", "base64":
		return JS{"type": "string", "contentEncoding": "base64"}
	case "hexBinary":
		return JS{"type": "string", "contentEncoding": "base16"}
	}
	return JS{"type": "string"}
}
