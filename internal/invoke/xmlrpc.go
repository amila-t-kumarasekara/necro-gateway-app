package invoke

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"necro-gateway/internal/xmlx"
)

const xrTime = "20060102T15:04:05"

func hintType(h map[string]any) string {
	switch t := h["type"].(type) {
	case string:
		return t
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok && s != "null" {
				return s
			}
		}
	}
	return ""
}

func hintMap(h map[string]any, k string) map[string]any {
	m, _ := h[k].(map[string]any)
	return m
}

func xrValue(v any, hint map[string]any) *xmlx.Elem {
	val := xmlx.NewElem("", "value")
	set := func(tag, text string) { val.Add(&xmlx.Elem{Local: tag, Text: text}) }
	switch x := v.(type) {
	case nil:
		val.Add(xmlx.NewElem("", "nil"))
	case bool:
		if x {
			set("boolean", "1")
		} else {
			set("boolean", "0")
		}
	case string:
		switch {
		case hint["format"] == "date-time":
			if t, err := time.Parse(time.RFC3339, x); err == nil {
				set("dateTime.iso8601", t.UTC().Format(xrTime))
			} else {
				set("dateTime.iso8601", x)
			}
		case hint["contentEncoding"] == "base64":
			set("base64", x)
		default:
			set("string", x)
		}
	case float64:
		if hintType(hint) != "number" && x == math.Trunc(x) && math.Abs(x) < 1e18 {
			xrInt(val, int64(x))
		} else {
			set("double", strconv.FormatFloat(x, 'f', -1, 64))
		}
	case int:
		xrInt(val, int64(x))
	case int64:
		xrInt(val, x)
	case json.Number:
		if i, err := x.Int64(); err == nil && hintType(hint) != "number" {
			xrInt(val, i)
		} else {
			set("double", x.String())
		}
	case []any:
		arr := val.Add(xmlx.NewElem("", "array"))
		data := arr.Add(xmlx.NewElem("", "data"))
		items := hintMap(hint, "items")
		for _, it := range x {
			data.Add(xrValue(it, items))
		}
	case map[string]any:
		st := val.Add(xmlx.NewElem("", "struct"))
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		props := hintMap(hint, "properties")
		for _, k := range keys {
			m := st.Add(xmlx.NewElem("", "member"))
			m.Add(&xmlx.Elem{Local: "name", Text: k})
			m.Add(xrValue(x[k], hintMap(props, k)))
		}
	default:
		set("string", fmt.Sprint(v))
	}
	return val
}

func xrInt(val *xmlx.Elem, i int64) {
	tag := "int"
	if i > math.MaxInt32 || i < math.MinInt32 {
		tag = "i8"
	}
	val.Add(&xmlx.Elem{Local: tag, Text: strconv.FormatInt(i, 10)})
}

// EncodeXMLRPCCall builds a <methodCall>. hints optionally carry per-parameter
// JSON Schemas so dates and doubles keep their wire types.
func EncodeXMLRPCCall(method string, params []any, hints []map[string]any) []byte {
	mc := xmlx.NewElem("", "methodCall")
	mc.Add(&xmlx.Elem{Local: "methodName", Text: method})
	ps := mc.Add(xmlx.NewElem("", "params"))
	for i, p := range params {
		var h map[string]any
		if i < len(hints) {
			h = hints[i]
		}
		ps.Add(xmlx.NewElem("", "param")).Add(xrValue(p, h))
	}
	return append([]byte(`<?xml version="1.0"?>`), mc.Marshal()...)
}

// DecodeXMLRPCValue decodes a <value> element.
func DecodeXMLRPCValue(v *xmlx.Node) (any, error) {
	if len(v.Children) == 0 {
		return v.Text, nil // untyped value defaults to string
	}
	t := v.Children[0]
	switch t.Local {
	case "i4", "int", "i8", "i2", "ex:i8":
		i, err := strconv.ParseInt(strings.TrimSpace(t.Text), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("bad integer %q", t.Text)
		}
		return i, nil
	case "boolean":
		return strings.TrimSpace(t.Text) == "1" || strings.EqualFold(strings.TrimSpace(t.Text), "true"), nil
	case "double", "float":
		f, err := strconv.ParseFloat(strings.TrimSpace(t.Text), 64)
		if err != nil {
			return nil, fmt.Errorf("bad double %q", t.Text)
		}
		return f, nil
	case "string":
		return t.Text, nil
	case "dateTime.iso8601":
		s := strings.TrimSpace(t.Text)
		for _, layout := range []string{xrTime, "2006-01-02T15:04:05", "20060102T150405"} {
			if tm, err := time.Parse(layout, s); err == nil {
				return tm.UTC().Format(time.RFC3339), nil
			}
		}
		return s, nil
	case "base64":
		return strings.TrimSpace(t.Text), nil
	case "nil":
		return nil, nil
	case "array":
		out := []any{}
		if d := t.Child("data"); d != nil {
			for _, e := range d.Kids("value") {
				x, err := DecodeXMLRPCValue(e)
				if err != nil {
					return nil, err
				}
				out = append(out, x)
			}
		}
		return out, nil
	case "struct":
		out := map[string]any{}
		for _, m := range t.Kids("member") {
			name := ""
			if n := m.Child("name"); n != nil {
				name = n.Text
			}
			vv := m.Child("value")
			if vv == nil {
				continue
			}
			x, err := DecodeXMLRPCValue(vv)
			if err != nil {
				return nil, err
			}
			out[name] = x
		}
		return out, nil
	}
	return nil, fmt.Errorf("unknown XML-RPC type <%s>", t.Local)
}

// DecodeXMLRPCResponse parses a <methodResponse>; a <fault> is returned as *Fault.
func DecodeXMLRPCResponse(body []byte) (any, error) {
	root, err := xmlx.ParseBytes(body)
	if err != nil {
		return nil, fmt.Errorf("unparseable XML-RPC response: %w", err)
	}
	if root.Local != "methodResponse" {
		return nil, fmt.Errorf("response root is <%s>, not methodResponse", root.Local)
	}
	if f := root.Child("fault"); f != nil {
		f2 := &Fault{Code: "0"}
		if v := f.Child("value"); v != nil {
			if m, err := DecodeXMLRPCValue(v); err == nil {
				if mm, ok := m.(map[string]any); ok {
					f2.Code = fmt.Sprint(mm["faultCode"])
					f2.String = fmt.Sprint(mm["faultString"])
				}
			}
		}
		return nil, f2
	}
	ps := root.Child("params")
	if ps == nil || ps.Child("param") == nil || ps.Child("param").Child("value") == nil {
		return nil, nil
	}
	return DecodeXMLRPCValue(ps.Child("param").Child("value"))
}

// DecodeXMLRPCCall parses a <methodCall> (used by the demo graveyard servers).
func DecodeXMLRPCCall(body []byte) (string, []any, error) {
	root, err := xmlx.ParseBytes(body)
	if err != nil {
		return "", nil, err
	}
	if root.Local != "methodCall" {
		return "", nil, fmt.Errorf("not a methodCall")
	}
	name := ""
	if n := root.Child("methodName"); n != nil {
		name = strings.TrimSpace(n.Text)
	}
	var params []any
	if ps := root.Child("params"); ps != nil {
		for _, p := range ps.Kids("param") {
			if v := p.Child("value"); v != nil {
				x, err := DecodeXMLRPCValue(v)
				if err != nil {
					return "", nil, err
				}
				params = append(params, x)
			}
		}
	}
	return name, params, nil
}

// EncodeXMLRPCResponse builds a successful <methodResponse>.
func EncodeXMLRPCResponse(v any) []byte {
	r := xmlx.NewElem("", "methodResponse")
	r.Add(xmlx.NewElem("", "params")).Add(xmlx.NewElem("", "param")).Add(xrValue(v, nil))
	return append([]byte(`<?xml version="1.0"?>`), r.Marshal()...)
}

// EncodeXMLRPCFault builds a <fault> response.
func EncodeXMLRPCFault(code int, msg string) []byte {
	r := xmlx.NewElem("", "methodResponse")
	r.Add(xmlx.NewElem("", "fault")).Add(xrValue(map[string]any{"faultCode": code, "faultString": msg}, nil))
	return append([]byte(`<?xml version="1.0"?>`), r.Marshal()...)
}
