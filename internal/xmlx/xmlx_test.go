package xmlx

import (
	"strings"
	"testing"
)

func TestRejectsEntityDeclarations(t *testing.T) {
	xxe := `<?xml version="1.0"?><!DOCTYPE x [<!ENTITY e SYSTEM "file:///etc/passwd">]><x>&e;</x>`
	if _, err := ParseBytes([]byte(xxe)); err == nil {
		t.Fatal("XXE payload must be rejected")
	}
	bomb := `<!DOCTYPE l [<!ENTITY a "aaaa"><!ENTITY b "&a;&a;&a;">]><l>&b;</l>`
	if _, err := ParseBytes([]byte(bomb)); err == nil {
		t.Fatal("entity expansion payload must be rejected")
	}
}

func TestDepthAndSizeLimits(t *testing.T) {
	deep := strings.Repeat("<a>", MaxDepth+5) + strings.Repeat("</a>", MaxDepth+5)
	if _, err := ParseBytes([]byte(deep)); err == nil {
		t.Error("over-deep document must be rejected")
	}
	big := "<a>" + strings.Repeat("x", 2048) + "</a>"
	if _, err := Parse(strings.NewReader(big), 1024); err == nil {
		t.Error("over-size document must be rejected")
	}
}

func TestQNameResolution(t *testing.T) {
	n, err := ParseBytes([]byte(`<a xmlns="urn:def" xmlns:t="urn:t"><b type="t:Foo"/><c xmlns:t="urn:other" type="t:Foo"/></a>`))
	if err != nil {
		t.Fatal(err)
	}
	if sp, l := n.Children[0].QName(n.Children[0].Attr("type")); sp != "urn:t" || l != "Foo" {
		t.Errorf("got {%s}%s", sp, l)
	}
	if sp, _ := n.Children[1].QName(n.Children[1].Attr("type")); sp != "urn:other" {
		t.Errorf("shadowed prefix not honoured: %s", sp)
	}
	if sp, _ := n.QName("Plain"); sp != "urn:def" {
		t.Errorf("default namespace not applied: %s", sp)
	}
}

func TestMarshalEscapesAndDeclaresNamespaces(t *testing.T) {
	e := NewElem("urn:x", "Root")
	c := e.Add(&Elem{NS: "urn:x", Local: "v", Text: `a<b&"c"`})
	c.SetQAttr(NSXSI, "type", NSXSD, "string")
	out := string(e.Marshal())
	for _, want := range []string{`xmlns:xsi=`, `xmlns:xsd=`, `a&lt;b&amp;&#34;c&#34;`, `xsi:type="xsd:string"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	if _, err := ParseBytes([]byte(out)); err != nil {
		t.Errorf("output must be well-formed: %v", err)
	}
}
