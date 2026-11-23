// Package schema parses XSD documents and maps them to JSON Schema (draft
// 2020-12) together with an ordered XML shape tree used for marshalling.
package schema

import (
	"strconv"
	"strings"

	"necro-gateway/internal/domain"
	"necro-gateway/internal/xmlx"
)

// Unbounded is the Max value for maxOccurs="unbounded".
const Unbounded = -1

// Schema is one parsed <xsd:schema>.
type Schema struct {
	TNS        string
	Qualified  bool // elementFormDefault="qualified"
	Elements   map[string]*Element
	Complex    map[string]*ComplexType
	Simple     map[string]*SimpleType
	Groups     map[string]*Group
	AttrGroups map[string][]*Attribute
}

// Element is an XSD element declaration or reference.
type Element struct {
	Name     string
	Ref      *domain.QName
	Type     *domain.QName
	Complex  *ComplexType
	Simple   *SimpleType
	Min, Max int
	Nillable bool
	Qual     bool // name is namespace-qualified in instance documents
	Schema   *Schema
	Doc      string
}

// Attribute is an XSD attribute declaration.
type Attribute struct {
	Name     string
	Type     *domain.QName
	Simple   *SimpleType
	Required bool
	Schema   *Schema
}

// Particle is a member of a model group.
type Particle struct {
	Elem  *Element
	Group *Group
	Any   bool
}

// Group is a sequence, choice or all model group (or a group reference).
type Group struct {
	Kind     string
	Min, Max int
	Items    []Particle
	Ref      *domain.QName
}

// ComplexType is an XSD complexType.
type ComplexType struct {
	Name          string
	Schema        *Schema
	Content       *Group
	Attrs         []*Attribute
	AttrGroups    []domain.QName
	Base          *domain.QName
	Derivation    string // extension | restriction
	SimpleContent bool
	ArrayItem     *domain.QName // soapenc:Array element type
}

// SimpleType is an XSD simpleType.
type SimpleType struct {
	Name     string
	Schema   *Schema
	Base     *domain.QName
	Inline   *SimpleType
	Enum     []string
	Pattern  string
	MinLen   *int
	MaxLen   *int
	Len      *int
	MinInc   string
	MaxInc   string
	MinExc   string
	MaxExc   string
	ListItem *domain.QName
	ListIn   *SimpleType
	Union    []*SimpleType
	UnionQ   []domain.QName
}

// Set is a collection of schemas indexed by target namespace.
type Set struct {
	byNS map[string][]*Schema
}

// NewSet creates an empty schema set.
func NewSet() *Set { return &Set{byNS: map[string][]*Schema{}} }

// Add parses an <xsd:schema> node. inheritNS is used for chameleon includes.
func (s *Set) Add(n *xmlx.Node, inheritNS string) *Schema {
	tns := n.Attr("targetNamespace")
	if tns == "" {
		tns = inheritNS
	}
	sc := &Schema{
		TNS: tns, Qualified: n.Attr("elementFormDefault") == "qualified",
		Elements: map[string]*Element{}, Complex: map[string]*ComplexType{}, Simple: map[string]*SimpleType{},
		Groups: map[string]*Group{}, AttrGroups: map[string][]*Attribute{},
	}
	var handle func(c *xmlx.Node)
	handle = func(c *xmlx.Node) {
		switch c.Local {
		case "element":
			e := parseElement(c, sc, true)
			sc.Elements[e.Name] = e
		case "complexType":
			ct := parseComplex(c, sc)
			sc.Complex[ct.Name] = ct
		case "simpleType":
			st := parseSimple(c, sc)
			sc.Simple[st.Name] = st
		case "group":
			if name := c.Attr("name"); name != "" {
				for _, k := range c.Children {
					if k.Local == "sequence" || k.Local == "choice" || k.Local == "all" {
						sc.Groups[name] = parseGroup(k, sc)
					}
				}
			}
		case "attributeGroup":
			if name := c.Attr("name"); name != "" {
				for _, k := range c.Children {
					if k.Local == "attribute" {
						sc.AttrGroups[name] = append(sc.AttrGroups[name], parseAttr(k, sc))
					}
				}
			}
		case "redefine":
			for _, k := range c.Children {
				handle(k)
			}
		}
	}
	for _, c := range n.Children {
		handle(c)
	}
	s.byNS[tns] = append(s.byNS[tns], sc)
	return sc
}

// Len returns the number of schemas in the set.
func (s *Set) Len() int {
	n := 0
	for _, v := range s.byNS {
		n += len(v)
	}
	return n
}

func (s *Set) element(q domain.QName) *Element {
	for _, sc := range s.byNS[q.Space] {
		if e, ok := sc.Elements[q.Local]; ok {
			return e
		}
	}
	return nil
}

func (s *Set) complexType(q domain.QName) *ComplexType {
	for _, sc := range s.byNS[q.Space] {
		if e, ok := sc.Complex[q.Local]; ok {
			return e
		}
	}
	return nil
}

func (s *Set) simpleType(q domain.QName) *SimpleType {
	for _, sc := range s.byNS[q.Space] {
		if e, ok := sc.Simple[q.Local]; ok {
			return e
		}
	}
	return nil
}

func (s *Set) group(q domain.QName) *Group {
	for _, sc := range s.byNS[q.Space] {
		if e, ok := sc.Groups[q.Local]; ok {
			return e
		}
	}
	return nil
}

func (s *Set) attrGroup(q domain.QName) []*Attribute {
	for _, sc := range s.byNS[q.Space] {
		if e, ok := sc.AttrGroups[q.Local]; ok {
			return e
		}
	}
	return nil
}

func qn(n *xmlx.Node, v string) *domain.QName {
	if v == "" {
		return nil
	}
	sp, l := n.QName(v)
	return &domain.QName{Space: sp, Local: l}
}

func occurs(n *xmlx.Node) (int, int) {
	min, max := 1, 1
	if v := n.Attr("minOccurs"); v != "" {
		if i, err := strconv.Atoi(v); err == nil {
			min = i
		}
	}
	if v := n.Attr("maxOccurs"); v != "" {
		if v == "unbounded" {
			max = Unbounded
		} else if i, err := strconv.Atoi(v); err == nil {
			max = i
		}
	}
	return min, max
}

func docOf(n *xmlx.Node) string {
	if a := n.Child("annotation"); a != nil {
		if d := a.Child("documentation"); d != nil {
			return strings.TrimSpace(d.Text)
		}
	}
	return ""
}

func parseElement(n *xmlx.Node, sc *Schema, global bool) *Element {
	e := &Element{Name: n.Attr("name"), Schema: sc, Nillable: n.Attr("nillable") == "true", Doc: docOf(n)}
	e.Min, e.Max = 1, 1
	if !global {
		e.Min, e.Max = occurs(n)
	}
	e.Ref = qn(n, n.Attr("ref"))
	e.Type = qn(n, n.Attr("type"))
	switch form := n.Attr("form"); {
	case global:
		e.Qual = true
	case form == "qualified":
		e.Qual = true
	case form == "unqualified":
		e.Qual = false
	default:
		e.Qual = sc.Qualified
	}
	for _, c := range n.Children {
		switch c.Local {
		case "complexType":
			e.Complex = parseComplex(c, sc)
		case "simpleType":
			e.Simple = parseSimple(c, sc)
		}
	}
	return e
}

func parseAttr(n *xmlx.Node, sc *Schema) *Attribute {
	a := &Attribute{Name: n.Attr("name"), Schema: sc, Required: n.Attr("use") == "required"}
	a.Type = qn(n, n.Attr("type"))
	if r := n.Attr("ref"); r != "" {
		_, l := n.QName(r)
		a.Name = l
	}
	if st := n.Child("simpleType"); st != nil {
		a.Simple = parseSimple(st, sc)
	}
	return a
}

func parseGroup(n *xmlx.Node, sc *Schema) *Group {
	g := &Group{Kind: n.Local}
	g.Min, g.Max = occurs(n)
	for _, c := range n.Children {
		switch c.Local {
		case "element":
			g.Items = append(g.Items, Particle{Elem: parseElement(c, sc, false)})
		case "sequence", "choice", "all":
			g.Items = append(g.Items, Particle{Group: parseGroup(c, sc)})
		case "group":
			if r := c.Attr("ref"); r != "" {
				gg := &Group{Kind: "sequence", Ref: qn(c, r)}
				gg.Min, gg.Max = occurs(c)
				g.Items = append(g.Items, Particle{Group: gg})
			}
		case "any":
			g.Items = append(g.Items, Particle{Any: true})
		}
	}
	return g
}

func parseComplex(n *xmlx.Node, sc *Schema) *ComplexType {
	ct := &ComplexType{Name: n.Attr("name"), Schema: sc}
	var body func(p *xmlx.Node)
	body = func(p *xmlx.Node) {
		for _, c := range p.Children {
			switch c.Local {
			case "sequence", "choice", "all":
				ct.Content = parseGroup(c, sc)
			case "group":
				if r := c.Attr("ref"); r != "" {
					gg := &Group{Kind: "sequence", Ref: qn(c, r)}
					gg.Min, gg.Max = occurs(c)
					ct.Content = gg
				}
			case "attribute":
				if at := c.AttrNS(xmlx.NSWSDL, "arrayType"); at != "" {
					q := qn(c, strings.TrimSuffix(strings.TrimSpace(at), "[]"))
					// strip any trailing dimension such as [3]
					if i := strings.IndexByte(at, '['); i >= 0 {
						q = qn(c, at[:i])
					}
					ct.ArrayItem = q
					continue
				}
				ct.Attrs = append(ct.Attrs, parseAttr(c, sc))
			case "attributeGroup":
				if r := c.Attr("ref"); r != "" {
					ct.AttrGroups = append(ct.AttrGroups, *qn(c, r))
				}
			}
		}
	}
	body(n)
	for _, cc := range n.Children {
		if cc.Local != "complexContent" && cc.Local != "simpleContent" {
			continue
		}
		ct.SimpleContent = cc.Local == "simpleContent"
		for _, d := range cc.Children {
			if d.Local != "extension" && d.Local != "restriction" {
				continue
			}
			ct.Derivation = d.Local
			ct.Base = qn(d, d.Attr("base"))
			if ct.Base != nil && ct.Base.Space == xmlx.NSSoapEnc && ct.Base.Local == "Array" {
				ct.Base = nil
				ct.Derivation = ""
				body(d)
				if ct.ArrayItem == nil && ct.Content != nil {
					// <sequence><element name="item" type="..."/></sequence> form
					for _, it := range ct.Content.Items {
						if it.Elem != nil && it.Elem.Type != nil {
							ct.ArrayItem = it.Elem.Type
						}
					}
				}
				if ct.ArrayItem == nil {
					ct.ArrayItem = &domain.QName{Space: xmlx.NSXSD, Local: "anyType"}
				}
				ct.Content = nil
				continue
			}
			body(d)
		}
	}
	return ct
}

func parseSimple(n *xmlx.Node, sc *Schema) *SimpleType {
	st := &SimpleType{Name: n.Attr("name"), Schema: sc}
	for _, c := range n.Children {
		switch c.Local {
		case "restriction":
			st.Base = qn(c, c.Attr("base"))
			if in := c.Child("simpleType"); in != nil {
				st.Inline = parseSimple(in, sc)
			}
			for _, f := range c.Children {
				v := f.Attr("value")
				switch f.Local {
				case "enumeration":
					st.Enum = append(st.Enum, v)
				case "pattern":
					st.Pattern = v
				case "minLength":
					st.MinLen = atoip(v)
				case "maxLength":
					st.MaxLen = atoip(v)
				case "length":
					st.Len = atoip(v)
				case "minInclusive":
					st.MinInc = v
				case "maxInclusive":
					st.MaxInc = v
				case "minExclusive":
					st.MinExc = v
				case "maxExclusive":
					st.MaxExc = v
				}
			}
		case "list":
			st.ListItem = qn(c, c.Attr("itemType"))
			if in := c.Child("simpleType"); in != nil {
				st.ListIn = parseSimple(in, sc)
			}
		case "union":
			for _, m := range strings.Fields(c.Attr("memberTypes")) {
				st.UnionQ = append(st.UnionQ, *qn(c, m))
			}
			for _, in := range c.Kids("simpleType") {
				st.Union = append(st.Union, parseSimple(in, sc))
			}
		}
	}
	return st
}

func atoip(s string) *int {
	i, err := strconv.Atoi(s)
	if err != nil {
		return nil
	}
	return &i
}
