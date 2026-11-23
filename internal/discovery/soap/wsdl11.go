package soap

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"necro-gateway/internal/domain"
	"necro-gateway/internal/schema"
	"necro-gateway/internal/xmlx"
)

// Descriptor is the result of walking a WSDL.
type Descriptor struct {
	Name     string
	Endpoint string
	Tools    []*domain.Tool
	Warnings []string
}

type key struct{ ns, name string }

type index struct {
	messages  map[key]*xmlx.Node
	portTypes map[key]*xmlx.Node
	bindings  map[key]*xmlx.Node
	tns       map[*xmlx.Node]string
}

func qkey(n *xmlx.Node, v string) key {
	sp, l := n.QName(v)
	return key{sp, l}
}

type candidate struct {
	version  string
	endpoint string
	binding  *xmlx.Node
	ptype    key
	ptNode   *xmlx.Node
}

// Describe walks the resolved WSDL and produces tools for every operation.
// slug prefixes tool names; fallbackEndpoint is used when the WSDL has no
// service/port address.
func Describe(r *Resolver, slug, fallbackEndpoint string) (*Descriptor, error) {
	if len(r.WSDLs) == 0 {
		return nil, fmt.Errorf("no WSDL documents loaded")
	}
	for _, d := range r.WSDLs {
		if d.Node.Local == "description" {
			return nil, fmt.Errorf("WSDL 2.0 is not supported yet (best-effort target); supply a WSDL 1.1 or use ?wsdl on the SOAP stack")
		}
	}
	ix := &index{messages: map[key]*xmlx.Node{}, portTypes: map[key]*xmlx.Node{}, bindings: map[key]*xmlx.Node{}, tns: map[*xmlx.Node]string{}}
	var services []*xmlx.Node
	desc := &Descriptor{}
	for _, d := range r.WSDLs {
		for _, c := range d.Node.Children {
			k := key{d.TNS, c.Attr("name")}
			ix.tns[c] = d.TNS
			switch c.Local {
			case "message":
				ix.messages[k] = c
			case "portType":
				ix.portTypes[k] = c
			case "binding":
				ix.bindings[k] = c
			case "service":
				services = append(services, c)
				if desc.Name == "" {
					desc.Name = c.Attr("name")
				}
			}
		}
	}

	// Collect candidate (portType, op) bindings, preferring SOAP 1.1.
	var cands []*candidate
	addCand := func(c *candidate) {
		for i, e := range cands {
			if e.ptype == c.ptype {
				if e.version == "1.2" && c.version == "1.1" {
					cands[i] = c
				}
				return
			}
		}
		cands = append(cands, c)
	}
	mk := func(bn *xmlx.Node, endpoint string) *candidate {
		ver, _ := soapBinding(bn)
		if ver == "" {
			return nil
		}
		pt := qkey(bn, bn.Attr("type"))
		node := ix.portTypes[pt]
		if node == nil {
			desc.Warnings = append(desc.Warnings, fmt.Sprintf("portType %s not found", pt.name))
			return nil
		}
		return &candidate{version: ver, endpoint: endpoint, binding: bn, ptype: pt, ptNode: node}
	}
	for _, s := range services {
		for _, p := range s.Kids("port") {
			bn := ix.bindings[qkey(p, p.Attr("binding"))]
			if bn == nil {
				continue
			}
			addr := ""
			for _, a := range p.Children {
				if a.Local == "address" {
					addr = a.Attr("location")
				}
			}
			if c := mk(bn, addr); c != nil {
				addCand(c)
			}
		}
	}
	if len(cands) == 0 { // no service element: use bindings directly
		var bkeys []key
		for k := range ix.bindings {
			bkeys = append(bkeys, k)
		}
		sort.Slice(bkeys, func(i, j int) bool { return bkeys[i].name < bkeys[j].name })
		for _, k := range bkeys {
			if c := mk(ix.bindings[k], fallbackEndpoint); c != nil {
				addCand(c)
			}
		}
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("WSDL has no SOAP bindings")
	}
	desc.Endpoint = cands[0].endpoint
	if desc.Endpoint == "" {
		desc.Endpoint = fallbackEndpoint
	}
	if desc.Name == "" {
		desc.Name = slug
	}

	used := map[string]bool{}
	for _, c := range cands {
		_, defStyle := soapBinding(c.binding)
		if defStyle == "" {
			defStyle = "document"
		}
		bops := c.binding.Kids("operation")
		opCount := map[string]int{}
		for _, op := range c.ptNode.Kids("operation") {
			name := op.Attr("name")
			nth := opCount[name]
			opCount[name]++
			var bop *xmlx.Node
			seen := 0
			for _, b := range bops {
				if b.Attr("name") == name {
					if seen == nth {
						bop = b
						break
					}
					seen++
				}
			}
			if bop == nil {
				desc.Warnings = append(desc.Warnings, fmt.Sprintf("operation %s has no binding", name))
				continue
			}
			tool, warns, err := buildTool(r.Schemas, ix, c, op, bop, defStyle, slug, c.endpoint)
			desc.Warnings = append(desc.Warnings, warns...)
			if err != nil {
				desc.Warnings = append(desc.Warnings, fmt.Sprintf("operation %s skipped: %v", name, err))
				continue
			}
			base := tool.Name
			for i := 2; used[tool.Name]; i++ {
				tool.Name = domain.SanitizeName(fmt.Sprintf("%s__%d", base, i))
			}
			used[tool.Name] = true
			desc.Tools = append(desc.Tools, tool)
		}
	}
	return desc, nil
}

// soapBinding returns the SOAP version and default style of a wsdl:binding.
func soapBinding(bn *xmlx.Node) (version, style string) {
	for _, c := range bn.Children {
		if c.Local == "binding" {
			switch c.Space {
			case xmlx.NSWSDLS11:
				return "1.1", c.Attr("style")
			case xmlx.NSWSDLS12:
				return "1.2", c.Attr("style")
			}
		}
	}
	return "", ""
}

func buildTool(set *schema.Set, ix *index, c *candidate, op, bop *xmlx.Node, defStyle, slug, endpoint string) (*domain.Tool, []string, error) {
	name := op.Attr("name")
	var warns []string
	style, action := defStyle, ""
	for _, x := range bop.Children {
		if x.Local == "operation" && (x.Space == xmlx.NSWSDLS11 || x.Space == xmlx.NSWSDLS12) {
			action = x.Attr("soapAction")
			if s := x.Attr("style"); s != "" {
				style = s
			}
		}
	}
	use, ns := "literal", ""
	var inFilter []string
	if in := bop.Child("input"); in != nil {
		for _, b := range in.Children {
			if b.Local == "body" {
				if u := b.Attr("use"); u != "" {
					use = u
				}
				ns = b.Attr("namespace")
				inFilter = strings.Fields(b.Attr("parts"))
			}
		}
	}
	if ns == "" {
		ns = ix.tns[op]
	}
	parts := func(el *xmlx.Node, filter []string) []schema.MessagePart {
		if el == nil {
			return nil
		}
		msg := ix.messages[qkey(el, el.Attr("message"))]
		if msg == nil {
			warns = append(warns, "message "+el.Attr("message")+" not found")
			return nil
		}
		var out []schema.MessagePart
		for _, p := range msg.Kids("part") {
			if len(filter) > 0 && !contains(filter, p.Attr("name")) {
				continue
			}
			mp := schema.MessagePart{Name: p.Attr("name")}
			if e := p.Attr("element"); e != "" {
				sp, l := p.QName(e)
				mp.Element = &domain.QName{Space: sp, Local: l}
			} else if t := p.Attr("type"); t != "" {
				sp, l := p.QName(t)
				mp.Type = &domain.QName{Space: sp, Local: l}
			}
			out = append(out, mp)
		}
		return out
	}
	inParts := parts(op.Child("input"), inFilter)
	outParts := parts(op.Child("output"), nil)

	m := schema.NewMapper(set)
	inSchema, inShape, wrapped := m.ForMessage(inParts, style, name)
	var outSchema schema.JS
	var outShape *domain.XMLShape
	if op.Child("output") != nil {
		outSchema, outShape, _ = m.ForMessage(outParts, style, name)
	}
	// ForMessage may attach the shared $defs to both; re-finish inSchema so it sees late additions.
	if len(m.Defs) > 0 {
		inSchema["$defs"] = m.Defs
		if outSchema != nil {
			outSchema["$defs"] = m.Defs
		}
	}
	warns = append(warns, m.Warnings...)
	inJSON, err := json.Marshal(inSchema)
	if err != nil {
		return nil, warns, err
	}
	t := &domain.Tool{
		Name:        domain.ToolName(slug, name),
		ServiceSlug: slug,
		Title:       titleOf(name),
		InputSchema: inJSON,
		InShape:     inShape,
		OutShape:    outShape,
		Source:      "wsdl",
		Enabled:     true,
		Annotations: domain.GuessAnnotations(name),
		Binding: domain.Binding{
			SOAPVersion: c.version, Style: style, Use: use, Wrapped: wrapped, SOAPAction: action,
			OperationName: name, OperationNS: ns,
		},
	}
	for _, p := range inParts {
		t.Binding.InputParts = append(t.Binding.InputParts, toPart(p))
	}
	for _, p := range outParts {
		t.Binding.OutputParts = append(t.Binding.OutputParts, toPart(p))
	}
	if outSchema != nil {
		if b, err := json.Marshal(outSchema); err == nil {
			t.OutputSchema = b
		}
	}
	doc := ""
	if d := op.Child("documentation"); d != nil {
		doc = d.Text
	}
	if doc == "" {
		doc = fmt.Sprintf("SOAP %s operation %s (%s/%s)", c.version, name, style, use)
	}
	t.Description = domain.SanitizeText(doc, 500)
	_ = endpoint
	return t, warns, nil
}

func toPart(p schema.MessagePart) domain.Part {
	return domain.Part{Name: p.Name, Element: p.Element, Type: p.Type}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func titleOf(op string) string {
	words := strings.Split(domain.Snake(op), "_")
	for i, w := range words {
		if w != "" {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// EndpointHost returns the host of u (helper for display).
func EndpointHost(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Host
}
