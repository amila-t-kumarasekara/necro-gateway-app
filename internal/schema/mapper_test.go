package schema

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"necro-gateway/internal/domain"
	"necro-gateway/internal/xmlx"

	"pgregory.net/rapid"
)

const xsdHeader = `<xsd:schema xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:tns="urn:t" targetNamespace="urn:t" elementFormDefault="qualified">`

type tb interface {
	Helper()
	Fatal(args ...any)
}

func mustSet(t tb, body string) *Set {
	t.Helper()
	n, err := xmlx.ParseBytes([]byte(xsdHeader + body + `</xsd:schema>`))
	if err != nil {
		t.Fatal(err)
	}
	s := NewSet()
	s.Add(n, "")
	return s
}

func mapEl(t tb, s *Set, name string) (JS, *domain.XMLShape) {
	t.Helper()
	m := NewMapper(s)
	js, sh, err := m.ForElement(domain.QName{Space: "urn:t", Local: name})
	if err != nil {
		t.Fatal(err)
	}
	return js, sh
}

func TestBuiltinMapping(t *testing.T) {
	s := mustSet(t, `<xsd:element name="E"><xsd:complexType><xsd:sequence>
	  <xsd:element name="i" type="xsd:int"/><xsd:element name="d" type="xsd:decimal"/>
	  <xsd:element name="t" type="xsd:dateTime" minOccurs="0"/><xsd:element name="b" type="xsd:boolean"/>
	  <xsd:element name="u" type="xsd:unsignedByte"/><xsd:element name="n" type="xsd:string" nillable="true"/>
	  <xsd:element name="l" type="xsd:string" maxOccurs="unbounded"/></xsd:sequence></xsd:complexType></xsd:element>`)
	js, _ := mapEl(t, s, "E")
	p := js["properties"].(JS)
	if p["i"].(JS)["type"] != "integer" || p["b"].(JS)["type"] != "boolean" {
		t.Fatalf("bad scalars: %v", p)
	}
	if p["d"].(JS)["type"] != "string" || p["d"].(JS)["pattern"] == nil {
		t.Errorf("decimal must be a pattern-constrained string: %v", p["d"])
	}
	if p["t"].(JS)["format"] != "date-time" {
		t.Errorf("dateTime format: %v", p["t"])
	}
	if p["u"].(JS)["maximum"] != 255 {
		t.Errorf("unsignedByte max: %v", p["u"])
	}
	if ty, _ := p["n"].(JS)["type"].([]any); len(ty) != 2 {
		t.Errorf("nillable should be [T, null]: %v", p["n"])
	}
	if p["l"].(JS)["type"] != "array" {
		t.Errorf("maxOccurs>1 should be array: %v", p["l"])
	}
	req := js["required"].([]string)
	for _, r := range req {
		if r == "t" {
			t.Error("optional element listed as required")
		}
	}
}

func TestEnumChoiceExtension(t *testing.T) {
	s := mustSet(t, `
	<xsd:simpleType name="Color"><xsd:restriction base="xsd:string"><xsd:enumeration value="R"/><xsd:enumeration value="G"/></xsd:restriction></xsd:simpleType>
	<xsd:complexType name="Base"><xsd:sequence><xsd:element name="id" type="xsd:int"/></xsd:sequence></xsd:complexType>
	<xsd:complexType name="Derived"><xsd:complexContent><xsd:extension base="tns:Base"><xsd:sequence>
	   <xsd:element name="color" type="tns:Color"/>
	   <xsd:choice><xsd:element name="a" type="xsd:string"/><xsd:element name="b" type="xsd:int"/></xsd:choice>
	</xsd:sequence></xsd:extension></xsd:complexContent></xsd:complexType>
	<xsd:element name="E" type="tns:Derived"/>`)
	js, sh := mapEl(t, s, "E")
	p := js["properties"].(JS)
	for _, k := range []string{"id", "color", "a", "b"} {
		if p[k] == nil {
			t.Fatalf("missing property %s in %v", k, p)
		}
	}
	if len(p["color"].(JS)["enum"].([]any)) != 2 {
		t.Error("enum lost")
	}
	if js["oneOf"] == nil {
		t.Error("choice should produce oneOf")
	}
	if sh.Children[0].Name.Local != "id" {
		t.Errorf("base children must come first, got %s", sh.Children[0].Name.Local)
	}
}

func TestSoapEncArray(t *testing.T) {
	n, err := xmlx.ParseBytes([]byte(`<xsd:schema xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:tns="urn:t" xmlns:soapenc="http://schemas.xmlsoap.org/soap/encoding/"
	  xmlns:wsdl="http://schemas.xmlsoap.org/wsdl/" targetNamespace="urn:t">
	  <xsd:complexType name="ArrayOfString"><xsd:complexContent><xsd:restriction base="soapenc:Array">
	    <xsd:attribute ref="soapenc:arrayType" wsdl:arrayType="xsd:string[]"/></xsd:restriction></xsd:complexContent></xsd:complexType></xsd:schema>`))
	if err != nil {
		t.Fatal(err)
	}
	s := NewSet()
	s.Add(n, "")
	m := NewMapper(s)
	js, sh := m.typeRef(domain.QName{Space: "urn:t", Local: "ArrayOfString"})
	if js["type"] != "array" || !sh.SoapArray || sh.Item.XSDType.Local != "string" {
		t.Fatalf("soapenc array mis-mapped: %v %+v", js, sh)
	}
}

func TestRecursiveUsesRef(t *testing.T) {
	s := mustSet(t, `<xsd:complexType name="Node"><xsd:sequence><xsd:element name="v" type="xsd:int"/>
	  <xsd:element name="next" type="tns:Node" minOccurs="0"/></xsd:sequence></xsd:complexType>
	  <xsd:element name="E" type="tns:Node"/>`)
	m := NewMapper(s)
	js, _, err := m.ForElement(domain.QName{Space: "urn:t", Local: "E"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(js)
	if !strings.Contains(string(b), `"$ref":"#/$defs/Node"`) || js["$defs"] == nil {
		t.Fatalf("expected $ref/$defs for recursion: %s", b)
	}
}

// ---- generators for property tests ----

type spec struct {
	min    int  // 0 or 1
	unb    bool // maxOccurs unbounded
	target int  // -1 = builtin string, else index of complex type
}

func genSpecs(t *rapid.T) [][]spec {
	n := rapid.IntRange(1, 5).Draw(t, "types")
	out := make([][]spec, n)
	for i := range out {
		k := rapid.IntRange(0, 4).Draw(t, fmt.Sprintf("elems%d", i))
		for j := 0; j < k; j++ {
			out[i] = append(out[i], spec{
				min:    rapid.IntRange(0, 1).Draw(t, "min"),
				unb:    rapid.Bool().Draw(t, "unb"),
				target: rapid.IntRange(-1, n-1).Draw(t, "target"),
			})
		}
	}
	return out
}

func xsdFor(specs [][]spec) string {
	var b strings.Builder
	for i, els := range specs {
		fmt.Fprintf(&b, `<xsd:complexType name="T%d"><xsd:sequence>`, i)
		for j, e := range els {
			typ := "xsd:string"
			if e.target >= 0 {
				typ = fmt.Sprintf("tns:T%d", e.target)
			}
			max := "1"
			if e.unb {
				max = "unbounded"
			}
			fmt.Fprintf(&b, `<xsd:element name="e%d" type="%s" minOccurs="%d" maxOccurs="%s"/>`, j, typ, e.min, max)
		}
		b.WriteString(`</xsd:sequence></xsd:complexType>`)
	}
	b.WriteString(`<xsd:element name="Root" type="tns:T0"/>`)
	return b.String()
}

func depth(v any) int {
	switch x := v.(type) {
	case map[string]any:
		d := 0
		for _, c := range x {
			if cd := depth(c); cd > d {
				d = cd
			}
		}
		return d + 1
	case []any:
		d := 0
		for _, c := range x {
			if cd := depth(c); cd > d {
				d = cd
			}
		}
		return d + 1
	}
	return 0
}

// P5: for any (possibly recursive) type graph, Map terminates with bounded depth.
func TestPropRecursiveTerminates(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		specs := genSpecs(t)
		s := mustSet(t, xsdFor(specs))
		js, _ := mapEl(t, s, "Root")
		b, err := json.Marshal(js)
		if err != nil {
			t.Fatal(err)
		}
		var generic any
		_ = json.Unmarshal(b, &generic)
		if d := depth(generic); d > 6*(MaxInlineDepth+2) {
			t.Fatalf("depth %d exceeds cap", d)
		}
	})
}

// P8: required contains exactly the root elements with minOccurs >= 1.
func TestPropRequiredMatchesMinOccurs(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		specs := genSpecs(t)
		s := mustSet(t, xsdFor(specs))
		js, _ := mapEl(t, s, "Root")
		got := map[string]bool{}
		if r, ok := js["required"].([]string); ok {
			for _, k := range r {
				got[k] = true
			}
		}
		for j, e := range specs[0] {
			name := fmt.Sprintf("e%d", j)
			if want := e.min >= 1; got[name] != want {
				t.Fatalf("%s: required=%v, minOccurs=%d", name, got[name], e.min)
			}
		}
		if len(got) > len(specs[0]) {
			t.Fatalf("extra required entries: %v", got)
		}
	})
}
