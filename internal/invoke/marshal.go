// Package invoke turns JSON tool arguments into SOAP / XML-RPC requests and
// legacy responses back into JSON. It never imports the discovery packages.
package invoke

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"necro-gateway/internal/domain"
	"necro-gateway/internal/xmlx"
)

func fmtScalar(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "", nil
	case string:
		return x, nil
	case bool:
		return strconv.FormatBool(x), nil
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1e15 {
			return strconv.FormatInt(int64(x), 10), nil
		}
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	case int:
		return strconv.Itoa(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case json.Number:
		return x.String(), nil
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			s, err := fmtScalar(e)
			if err != nil {
				return "", err
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, " "), nil
	}
	return "", fmt.Errorf("cannot render %T as XML text", v)
}

// buildElems renders v according to shape sh. Arrays produce several sibling
// elements, hence the slice result. encoded adds xsi:type (SOAP rpc/encoded).
func buildElems(sh *domain.XMLShape, v any, encoded bool) ([]*xmlx.Elem, error) {
	switch sh.Kind {
	case domain.KindArray:
		items, ok := v.([]any)
		if !ok {
			items = []any{v}
		}
		if sh.SoapArray {
			e := xmlx.NewElem(sh.Name.Space, sh.Name.Local)
			itemType := "anyType"
			itemNS := xmlx.NSXSD
			if sh.Item != nil {
				if sh.Item.XSDType.Local != "" {
					itemType, itemNS = sh.Item.XSDType.Local, sh.Item.XSDType.Space
				}
			}
			e.SetQAttr(xmlx.NSXSI, "type", xmlx.NSSoapEnc, "Array")
			e.SetAttr(xmlx.NSSoapEnc, "arrayType", "")
			e.Attrs[len(e.Attrs)-1] = xmlx.Attr{NS: xmlx.NSSoapEnc, Local: "arrayType", Value: fmt.Sprintf("%s[%d]", itemType, len(items)), ValueNS: itemNS}
			item := sh.Item
			if item == nil {
				item = &domain.XMLShape{Kind: domain.KindAny}
			}
			ic := *item
			if ic.Name.Local == "" {
				ic.Name.Local = "item"
			}
			for _, it := range items {
				es, err := buildElems(&ic, it, encoded)
				if err != nil {
					return nil, err
				}
				for _, c := range es {
					e.Add(c)
				}
			}
			return []*xmlx.Elem{e}, nil
		}
		var out []*xmlx.Elem
		for _, it := range items {
			es, err := buildElems(sh.Item, it, encoded)
			if err != nil {
				return nil, err
			}
			out = append(out, es...)
		}
		return out, nil
	case domain.KindSimple:
		e := xmlx.NewElem(sh.Name.Space, sh.Name.Local)
		if v == nil {
			if sh.Nillable {
				e.SetAttr(xmlx.NSXSI, "nil", "true")
			}
			return []*xmlx.Elem{e}, nil
		}
		t, err := fmtScalar(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", sh.Name.Local, err)
		}
		e.Text = t
		if encoded && sh.XSDType.Local != "" && !strings.HasPrefix(sh.XSDType.Local, "#") {
			e.SetQAttr(xmlx.NSXSI, "type", xmlx.NSXSD, sh.XSDType.Local)
		}
		return []*xmlx.Elem{e}, nil
	case domain.KindComplex:
		e := xmlx.NewElem(sh.Name.Space, sh.Name.Local)
		if v == nil {
			e.SetAttr(xmlx.NSXSI, "nil", "true")
			return []*xmlx.Elem{e}, nil
		}
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: expected object, got %T", sh.Name.Local, v)
		}
		if encoded && sh.XSDType.Local != "" {
			e.SetQAttr(xmlx.NSXSI, "type", sh.XSDType.Space, sh.XSDType.Local)
		}
		if err := fillComplex(e, sh, obj, encoded); err != nil {
			return nil, err
		}
		return []*xmlx.Elem{e}, nil
	default: // any
		return buildAny(sh.Name, v), nil
	}
}

func fillComplex(e *xmlx.Elem, sh *domain.XMLShape, obj map[string]any, encoded bool) error {
	used := map[string]bool{}
	for _, c := range sh.Children {
		k := c.JSONKey()
		val, present := obj[k]
		if !present {
			continue
		}
		used[k] = true
		switch {
		case c.Attr:
			s, err := fmtScalar(val)
			if err != nil {
				return err
			}
			e.SetAttr("", c.Name.Local, s)
		case k == "#text":
			s, err := fmtScalar(val)
			if err != nil {
				return err
			}
			e.Text = s
		default:
			kids, err := buildElems(c, val, encoded)
			if err != nil {
				return err
			}
			for _, kid := range kids {
				e.Add(kid)
			}
		}
	}
	// Keep unknown keys (schema gaps) rather than silently dropping them.
	var extra []string
	for k := range obj {
		if !used[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		if strings.HasPrefix(k, "@") || k == "#text" {
			continue
		}
		for _, kid := range buildAny(domain.QName{Local: k}, obj[k]) {
			e.Add(kid)
		}
	}
	return nil
}

func buildAny(name domain.QName, v any) []*xmlx.Elem {
	switch x := v.(type) {
	case nil:
		e := xmlx.NewElem(name.Space, name.Local)
		e.SetAttr(xmlx.NSXSI, "nil", "true")
		return []*xmlx.Elem{e}
	case []any:
		var out []*xmlx.Elem
		for _, it := range x {
			out = append(out, buildAny(name, it)...)
		}
		return out
	case map[string]any:
		e := xmlx.NewElem(name.Space, name.Local)
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch {
			case k == "#text":
				e.Text, _ = fmtScalar(x[k])
			case strings.HasPrefix(k, "@"):
				s, _ := fmtScalar(x[k])
				e.SetAttr("", k[1:], s)
			default:
				for _, c := range buildAny(domain.QName{Space: name.Space, Local: k}, x[k]) {
					e.Add(c)
				}
			}
		}
		return []*xmlx.Elem{e}
	}
	e := xmlx.NewElem(name.Space, name.Local)
	e.Text, _ = fmtScalar(v)
	return []*xmlx.Elem{e}
}

// ---------- decoding ----------

type ctx struct {
	ids map[string]*xmlx.Node
}

func newCtx(root *xmlx.Node) *ctx {
	c := &ctx{ids: map[string]*xmlx.Node{}}
	var walk func(*xmlx.Node)
	walk = func(n *xmlx.Node) {
		if id := n.Attr("id"); id != "" {
			c.ids[id] = n
		}
		for _, k := range n.Children {
			walk(k)
		}
	}
	walk(root)
	return c
}

// deref follows SOAP-encoding href="#id" multi-ref pointers.
func (c *ctx) deref(n *xmlx.Node) *xmlx.Node {
	for i := 0; i < 20; i++ {
		h := n.Attr("href")
		if h == "" || !strings.HasPrefix(h, "#") {
			return n
		}
		t, ok := c.ids[h[1:]]
		if !ok {
			return n
		}
		n = t
	}
	return n
}

func isNil(n *xmlx.Node) bool {
	v := n.AttrNS(xmlx.NSXSI, "nil")
	return v == "true" || v == "1"
}

func coerce(text string, xt domain.QName) any {
	switch xt.Local {
	case "int", "integer", "long", "short", "byte", "unsignedByte", "unsignedShort", "unsignedInt", "unsignedLong",
		"nonNegativeInteger", "positiveInteger", "nonPositiveInteger", "negativeInteger":
		t := strings.TrimSpace(text)
		if i, err := strconv.ParseInt(t, 10, 64); err == nil {
			return i
		}
		if u, err := strconv.ParseUint(t, 10, 64); err == nil {
			return u
		}
		return text
	case "float", "double":
		if f, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return f
		}
		return text
	case "boolean":
		switch strings.TrimSpace(text) {
		case "true", "1":
			return true
		case "false", "0":
			return false
		}
		return text
	case "#list":
		f := strings.Fields(text)
		out := make([]any, len(f))
		for i, s := range f {
			out[i] = s
		}
		return out
	case "decimal":
		return strings.TrimSpace(text)
	}
	return text
}

func unmarshal(sh *domain.XMLShape, n *xmlx.Node, c *ctx, depth int) any {
	if depth > 64 {
		return nil
	}
	n = c.deref(n)
	if isNil(n) {
		return nil
	}
	switch sh.Kind {
	case domain.KindSimple:
		xt := sh.XSDType
		if xt.Local == "" {
			if t := n.AttrNS(xmlx.NSXSI, "type"); t != "" {
				_, xt.Local = n.QName(t)
			}
		}
		return coerce(n.Text, xt)
	case domain.KindArray:
		item := sh.Item
		if item == nil {
			item = &domain.XMLShape{Kind: domain.KindAny}
		}
		if !sh.SoapArray {
			return []any{unmarshal(item, n, c, depth+1)}
		}
		out := []any{}
		for _, k := range n.Children {
			out = append(out, unmarshal(item, k, c, depth+1))
		}
		return out
	case domain.KindComplex:
		obj := map[string]any{}
		matched := map[*xmlx.Node]bool{}
		for _, ch := range sh.Children {
			key := ch.JSONKey()
			switch {
			case ch.Attr:
				if v, ok := n.Attrs[ch.Name.Local]; ok {
					obj[key] = coerce(v, ch.XSDType)
				}
			case key == "#text":
				obj[key] = coerce(n.Text, ch.XSDType)
			case ch.Kind == domain.KindArray && !ch.SoapArray:
				var items []any
				for _, k := range n.Kids(ch.Name.Local) {
					matched[k] = true
					items = append(items, unmarshal(ch.Item, k, c, depth+1))
				}
				if items != nil {
					obj[key] = items
				}
			default:
				if k := n.Child(ch.Name.Local); k != nil {
					matched[k] = true
					obj[key] = unmarshal(ch, k, c, depth+1)
				}
			}
		}
		for _, k := range n.Children { // never drop data we could not map
			if !matched[k] {
				addGeneric(obj, k, c, depth+1)
			}
		}
		return obj
	}
	return generic(n, c, depth+1)
}

func addGeneric(obj map[string]any, k *xmlx.Node, c *ctx, depth int) {
	v := generic(k, c, depth)
	if old, ok := obj[k.Local]; ok {
		if arr, isArr := old.([]any); isArr {
			obj[k.Local] = append(arr, v)
		} else {
			obj[k.Local] = []any{old, v}
		}
		return
	}
	obj[k.Local] = v
}

// generic converts arbitrary XML to JSON using xsi:type hints only.
func generic(n *xmlx.Node, c *ctx, depth int) any {
	if depth > 64 {
		return nil
	}
	n = c.deref(n)
	if isNil(n) {
		return nil
	}
	var xt domain.QName
	if t := n.AttrNS(xmlx.NSXSI, "type"); t != "" {
		_, xt.Local = n.QName(t)
	}
	hasAttrs := false
	attrs := map[string]any{}
	for k, v := range n.Attrs {
		if strings.HasPrefix(k, "{") || k == "id" || k == "href" {
			continue
		}
		hasAttrs = true
		attrs["@"+k] = v
	}
	if len(n.Children) == 0 {
		if !hasAttrs {
			return coerce(n.Text, xt)
		}
		attrs["#text"] = coerce(n.Text, xt)
		return attrs
	}
	if xt.Local == "Array" {
		out := []any{}
		for _, k := range n.Children {
			out = append(out, generic(k, c, depth+1))
		}
		return out
	}
	obj := attrs
	for _, k := range n.Children {
		addGeneric(obj, k, c, depth+1)
	}
	return obj
}
