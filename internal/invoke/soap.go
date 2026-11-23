package invoke

import (
	"fmt"
	"strings"

	"necro-gateway/internal/domain"
	"necro-gateway/internal/xmlx"
)

// Fault is a SOAP or XML-RPC fault returned by the legacy service.
type Fault struct {
	Code   string `json:"code"`
	String string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// Error implements error.
func (f *Fault) Error() string { return fmt.Sprintf("fault %s: %s", f.Code, f.String) }

const nsWSSE = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"

// Request is a prepared HTTP request body with headers.
type Request struct {
	Body        []byte
	ContentType string
	Headers     map[string]string
}

func envNS(version string) string {
	if version == "1.2" {
		return xmlx.NSSoap12
	}
	return xmlx.NSSoap11
}

// BuildSOAPRequest builds the envelope for a SOAP tool.
func BuildSOAPRequest(t *domain.Tool, args map[string]any, auth *domain.AuthConfig) (*Request, error) {
	b := t.Binding
	ns := envNS(b.SOAPVersion)
	env := xmlx.NewElem(ns, "Envelope")
	if auth != nil && auth.Type == "wsse" {
		h := env.Add(xmlx.NewElem(ns, "Header"))
		sec := h.Add(xmlx.NewElem(nsWSSE, "Security"))
		mu := "1"
		if b.SOAPVersion == "1.2" {
			mu = "true"
		}
		sec.SetAttr(ns, "mustUnderstand", mu)
		tok := sec.Add(xmlx.NewElem(nsWSSE, "UsernameToken"))
		tok.Add(&xmlx.Elem{NS: nsWSSE, Local: "Username", Text: auth.Username})
		pw := &xmlx.Elem{NS: nsWSSE, Local: "Password", Text: auth.Password}
		pw.SetAttr("", "Type", "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordText")
		tok.Add(pw)
	}
	body := env.Add(xmlx.NewElem(ns, "Body"))
	encoded := b.Use == "encoded"
	in := t.InShape
	if in == nil {
		in = &domain.XMLShape{Kind: domain.KindComplex}
	}
	switch {
	case b.Style == "rpc":
		op := body.Add(xmlx.NewElem(b.OperationNS, b.OperationName))
		if encoded {
			op.SetAttr(ns, "encodingStyle", xmlx.NSSoapEnc)
		}
		if err := fillComplex(op, in, args, encoded); err != nil {
			return nil, err
		}
	case in.Name.Local != "": // document/literal wrapped
		es, err := buildElems(in, args, false)
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			body.Add(e)
		}
	default: // document/literal bare
		for _, c := range in.Children {
			v, ok := args[c.JSONKey()]
			if !ok {
				continue
			}
			es, err := buildElems(c, v, false)
			if err != nil {
				return nil, err
			}
			for _, e := range es {
				body.Add(e)
			}
		}
	}
	req := &Request{Body: append([]byte(`<?xml version="1.0" encoding="UTF-8"?>`), env.Marshal()...), Headers: map[string]string{}}
	if b.SOAPVersion == "1.2" {
		ct := "application/soap+xml; charset=utf-8"
		if b.SOAPAction != "" {
			ct += `; action="` + b.SOAPAction + `"`
		}
		req.ContentType = ct
	} else {
		req.ContentType = "text/xml; charset=utf-8"
		req.Headers["SOAPAction"] = `"` + b.SOAPAction + `"`
	}
	return req, nil
}

// ParseSOAPResponse converts a SOAP response body to JSON. A SOAP fault is
// returned as *Fault.
func ParseSOAPResponse(t *domain.Tool, body []byte) (any, error) {
	root, err := xmlx.ParseBytes(body)
	if err != nil {
		return nil, fmt.Errorf("unparseable SOAP response: %w", err)
	}
	if root.Local != "Envelope" {
		return nil, fmt.Errorf("response root is <%s>, not a SOAP Envelope", root.Local)
	}
	bodyN := root.Child("Body")
	if bodyN == nil {
		return nil, fmt.Errorf("SOAP response has no Body")
	}
	if f := bodyN.Child("Fault"); f != nil {
		return nil, parseFault(f)
	}
	c := newCtx(bodyN)
	var first *xmlx.Node
	for _, k := range bodyN.Children {
		if k.Attr("id") == "" || k.Local != "multiRef" {
			first = k
			break
		}
	}
	out := t.OutShape
	if out == nil {
		if first == nil {
			return map[string]any{}, nil
		}
		return wrapResult(generic(first, c, 0)), nil
	}
	var v any
	switch {
	case t.Binding.Style == "rpc" || out.Name.Local != "":
		if first == nil {
			return map[string]any{}, nil
		}
		v = unmarshal(out, first, c, 0)
	default:
		v = unmarshal(out, bodyN, c, 0)
	}
	return wrapResult(v), nil
}

func wrapResult(v any) any {
	if _, ok := v.(map[string]any); ok {
		return v
	}
	return map[string]any{"value": v}
}

func parseFault(f *xmlx.Node) *Fault {
	out := &Fault{}
	if c := f.Child("faultcode"); c != nil { // 1.1
		out.Code = strings.TrimSpace(c.Text)
		if s := f.Child("faultstring"); s != nil {
			out.String = strings.TrimSpace(s.Text)
		}
		if d := f.Child("detail"); d != nil {
			out.Detail = strings.TrimSpace(textOf(d))
		}
		return out
	}
	if c := f.Child("Code"); c != nil { // 1.2
		if v := c.Child("Value"); v != nil {
			out.Code = strings.TrimSpace(v.Text)
		}
		if sc := c.Child("Subcode"); sc != nil {
			if v := sc.Child("Value"); v != nil {
				out.Code += "/" + strings.TrimSpace(v.Text)
			}
		}
	}
	if r := f.Child("Reason"); r != nil {
		if tx := r.Child("Text"); tx != nil {
			out.String = strings.TrimSpace(tx.Text)
		}
	}
	if d := f.Child("Detail"); d != nil {
		out.Detail = strings.TrimSpace(textOf(d))
	}
	return out
}

func textOf(n *xmlx.Node) string {
	s := n.Text
	for _, c := range n.Children {
		s += " " + textOf(c)
	}
	return strings.TrimSpace(s)
}
