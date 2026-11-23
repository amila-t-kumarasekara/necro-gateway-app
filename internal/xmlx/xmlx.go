// Package xmlx provides a small namespace-aware XML DOM used for WSDL, XSD,
// SOAP and XML-RPC processing. It never expands external entities and rejects
// DOCTYPE declarations that declare entities.
package xmlx

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// MaxDepth is the maximum element nesting accepted by Parse.
const MaxDepth = 100

// Well-known namespaces.
const (
	NSXSD     = "http://www.w3.org/2001/XMLSchema"
	NSXSI     = "http://www.w3.org/2001/XMLSchema-instance"
	NSSoap11  = "http://schemas.xmlsoap.org/soap/envelope/"
	NSSoap12  = "http://www.w3.org/2003/05/soap-envelope"
	NSSoapEnc = "http://schemas.xmlsoap.org/soap/encoding/"
	NSWSDL    = "http://schemas.xmlsoap.org/wsdl/"
	NSWSDLS11 = "http://schemas.xmlsoap.org/wsdl/soap/"
	NSWSDLS12 = "http://schemas.xmlsoap.org/wsdl/soap12/"
)

// Node is one parsed XML element.
type Node struct {
	Space, Local string
	Attrs        map[string]string // unqualified name, or "{uri}local" when qualified
	NS           map[string]string // prefix -> uri in scope ("" = default namespace)
	Children     []*Node
	Text         string // concatenated direct character data
	Parent       *Node
}

// Parse reads one XML document. limit caps the bytes read (0 = 10 MiB).
func Parse(r io.Reader, limit int64) (*Node, error) {
	if limit <= 0 {
		limit = 10 << 20
	}
	lr := &io.LimitedReader{R: r, N: limit + 1}
	dec := xml.NewDecoder(lr)
	dec.Strict = true
	dec.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	var root, cur *Node
	var text bytes.Buffer
	depth := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if lr.N <= 0 {
				return nil, fmt.Errorf("document exceeds %d bytes", limit)
			}
			return nil, fmt.Errorf("xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			if strings.Contains(strings.ToUpper(string(t)), "ENTITY") {
				return nil, errors.New("xml: DOCTYPE with ENTITY declarations is not allowed")
			}
		case xml.StartElement:
			depth++
			if depth > MaxDepth {
				return nil, errors.New("xml: nesting too deep")
			}
			n := &Node{Space: t.Name.Space, Local: t.Name.Local, Attrs: map[string]string{}, Parent: cur}
			n.NS = nil
			for _, a := range t.Attr {
				switch {
				case a.Name.Space == "xmlns":
					if n.NS == nil {
						n.NS = copyMap(parentNS(cur))
					}
					n.NS[a.Name.Local] = a.Value
				case a.Name.Space == "" && a.Name.Local == "xmlns":
					if n.NS == nil {
						n.NS = copyMap(parentNS(cur))
					}
					n.NS[""] = a.Value
				case a.Name.Space == "":
					n.Attrs[a.Name.Local] = a.Value
				default:
					n.Attrs["{"+a.Name.Space+"}"+a.Name.Local] = a.Value
				}
			}
			if n.NS == nil {
				n.NS = parentNS(cur)
			}
			if cur != nil {
				cur.Text += text.String()
				cur.Children = append(cur.Children, n)
			} else if root == nil {
				root = n
			}
			text.Reset()
			cur = n
		case xml.EndElement:
			cur.Text += text.String()
			text.Reset()
			cur = cur.Parent
			depth--
		case xml.CharData:
			text.Write(t)
		}
	}
	if root == nil {
		return nil, errors.New("xml: empty document")
	}
	return root, nil
}

// ParseBytes is Parse over a byte slice.
func ParseBytes(b []byte) (*Node, error) { return Parse(bytes.NewReader(b), int64(len(b))+1) }

func parentNS(p *Node) map[string]string {
	if p == nil {
		return map[string]string{}
	}
	return p.NS
}

func copyMap(m map[string]string) map[string]string {
	o := make(map[string]string, len(m)+1)
	for k, v := range m {
		o[k] = v
	}
	return o
}

// Attr returns an unqualified attribute value.
func (n *Node) Attr(name string) string { return n.Attrs[name] }

// AttrNS returns a namespace-qualified attribute value.
func (n *Node) AttrNS(space, local string) string { return n.Attrs["{"+space+"}"+local] }

// Is reports whether the node has the given local name (any namespace).
func (n *Node) Is(local string) bool { return n != nil && n.Local == local }

// Child returns the first child element with the given local name.
func (n *Node) Child(local string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Local == local {
			return c
		}
	}
	return nil
}

// Kids returns all children with the given local name.
func (n *Node) Kids(local string) []*Node {
	var out []*Node
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Local == local {
			out = append(out, c)
		}
	}
	return out
}

// QName resolves a prefixed name such as "tns:Foo" against the node's scope.
func (n *Node) QName(s string) (space, local string) {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, ':'); i >= 0 {
		return n.NS[s[:i]], s[i+1:]
	}
	return n.NS[""], s
}

// ---------- building ----------

// Attr is an attribute on a built element.
// ValueNS, when set, makes the value a QName in that namespace (prefix is added on Marshal).
type Attr struct{ NS, Local, Value, ValueNS string }

// Elem is an element under construction.
type Elem struct {
	NS, Local string
	Attrs     []Attr
	Children  []*Elem
	Text      string
}

// NewElem creates an element.
func NewElem(ns, local string) *Elem { return &Elem{NS: ns, Local: local} }

// Add appends and returns a child.
func (e *Elem) Add(c *Elem) *Elem { e.Children = append(e.Children, c); return c }

// SetAttr adds an attribute.
func (e *Elem) SetAttr(ns, local, v string) {
	e.Attrs = append(e.Attrs, Attr{NS: ns, Local: local, Value: v})
}

// SetQAttr adds an attribute whose value is a QName in namespace vns.
func (e *Elem) SetQAttr(ns, local, vns, v string) {
	e.Attrs = append(e.Attrs, Attr{NS: ns, Local: local, Value: v, ValueNS: vns})
}

var preferred = map[string]string{
	NSSoap11: "soapenv", NSSoap12: "soapenv", NSXSI: "xsi", NSXSD: "xsd", NSSoapEnc: "soapenc",
	"http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd": "wsse",
}

// Marshal serialises the tree, declaring every namespace on the root element.
func (e *Elem) Marshal() []byte {
	set := map[string]bool{}
	var walk func(*Elem)
	walk = func(x *Elem) {
		if x.NS != "" {
			set[x.NS] = true
		}
		for _, a := range x.Attrs {
			if a.NS != "" {
				set[a.NS] = true
			}
			if a.ValueNS != "" {
				set[a.ValueNS] = true
			}
		}
		for _, c := range x.Children {
			walk(c)
		}
	}
	walk(e)
	uris := make([]string, 0, len(set))
	for u := range set {
		uris = append(uris, u)
	}
	sort.Strings(uris)
	prefix := map[string]string{}
	used := map[string]bool{}
	for _, u := range uris {
		if p, ok := preferred[u]; ok && !used[p] {
			prefix[u] = p
			used[p] = true
		}
	}
	i := 1
	for _, u := range uris {
		if _, ok := prefix[u]; ok {
			continue
		}
		for {
			p := fmt.Sprintf("ns%d", i)
			i++
			if !used[p] {
				prefix[u] = p
				used[p] = true
				break
			}
		}
	}
	var b bytes.Buffer
	var emit func(x *Elem, root bool)
	qn := func(ns, l string) string {
		if ns == "" {
			return l
		}
		return prefix[ns] + ":" + l
	}
	emit = func(x *Elem, root bool) {
		name := qn(x.NS, x.Local)
		b.WriteString("<" + name)
		if root {
			for _, u := range uris {
				b.WriteString(" xmlns:" + prefix[u] + `="`)
				_ = xml.EscapeText(&b, []byte(u))
				b.WriteString(`"`)
			}
		}
		for _, a := range x.Attrs {
			b.WriteString(" " + qn(a.NS, a.Local) + `="`)
			val := a.Value
			if a.ValueNS != "" {
				val = prefix[a.ValueNS] + ":" + val
			}
			_ = xml.EscapeText(&b, []byte(val))
			b.WriteString(`"`)
		}
		if len(x.Children) == 0 && x.Text == "" {
			b.WriteString("/>")
			return
		}
		b.WriteString(">")
		_ = xml.EscapeText(&b, []byte(x.Text))
		for _, c := range x.Children {
			emit(c, false)
		}
		b.WriteString("</" + name + ">")
	}
	emit(e, true)
	return b.Bytes()
}
