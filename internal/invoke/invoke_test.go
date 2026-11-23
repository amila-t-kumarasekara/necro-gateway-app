package invoke

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"necro-gateway/internal/domain"
	"necro-gateway/internal/xmlx"

	"pgregory.net/rapid"
)

const tns = "urn:test"

func simple(name, xsd string) *domain.XMLShape {
	return &domain.XMLShape{Name: domain.QName{Space: tns, Local: name}, Kind: domain.KindSimple,
		XSDType: domain.QName{Space: xmlx.NSXSD, Local: xsd}, Qualified: true}
}

func TestSOAPDocLiteralWrappedRequest(t *testing.T) {
	tool := &domain.Tool{
		InShape: &domain.XMLShape{Name: domain.QName{Space: tns, Local: "Add"}, Kind: domain.KindComplex,
			Children: []*domain.XMLShape{simple("intA", "int"), simple("intB", "int")}},
		Binding: domain.Binding{SOAPVersion: "1.1", Style: "document", Use: "literal", SOAPAction: "urn:test/Add", OperationName: "Add"},
	}
	req, err := BuildSOAPRequest(tool, map[string]any{"intB": float64(2), "intA": float64(40)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := string(req.Body)
	// children must follow schema order (intA before intB) regardless of JSON order
	if strings.Index(s, "intA") > strings.Index(s, "intB") || !strings.Contains(s, ">40<") {
		t.Fatalf("bad ordering/body: %s", s)
	}
	if req.Headers["SOAPAction"] != `"urn:test/Add"` || !strings.HasPrefix(req.ContentType, "text/xml") {
		t.Errorf("1.1 headers wrong: %v %q", req.Headers, req.ContentType)
	}
}

func TestSOAP12Headers(t *testing.T) {
	tool := &domain.Tool{InShape: &domain.XMLShape{Name: domain.QName{Space: tns, Local: "X"}, Kind: domain.KindComplex},
		Binding: domain.Binding{SOAPVersion: "1.2", Style: "document", SOAPAction: "urn:x"}}
	req, _ := BuildSOAPRequest(tool, nil, nil)
	if !strings.HasPrefix(req.ContentType, "application/soap+xml") || !strings.Contains(req.ContentType, `action="urn:x"`) {
		t.Errorf("1.2 content type: %q", req.ContentType)
	}
	if !strings.Contains(string(req.Body), xmlx.NSSoap12) {
		t.Error("1.2 envelope namespace missing")
	}
}

func TestWSSEHeader(t *testing.T) {
	tool := &domain.Tool{InShape: &domain.XMLShape{Kind: domain.KindComplex, Name: domain.QName{Local: "Op"}}, Binding: domain.Binding{SOAPVersion: "1.1", Style: "rpc", OperationName: "Op", OperationNS: "urn:x"}}
	req, _ := BuildSOAPRequest(tool, nil, &domain.AuthConfig{Type: "wsse", Username: "u", Password: "p&q"})
	s := string(req.Body)
	if !strings.Contains(s, "UsernameToken") || !strings.Contains(s, "p&amp;q") {
		t.Errorf("wsse header missing/unescaped: %s", s)
	}
}

func TestRPCEncodedRequestHasXsiType(t *testing.T) {
	tool := &domain.Tool{
		InShape: &domain.XMLShape{Kind: domain.KindComplex, Children: []*domain.XMLShape{
			{Name: domain.QName{Local: "accountId"}, Kind: domain.KindSimple, XSDType: domain.QName{Space: xmlx.NSXSD, Local: "string"}}}},
		Binding: domain.Binding{SOAPVersion: "1.1", Style: "rpc", Use: "encoded", OperationName: "GetBalance", OperationNS: "urn:cryptbank"},
	}
	req, err := BuildSOAPRequest(tool, map[string]any{"accountId": "666"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := string(req.Body)
	if !strings.Contains(s, "encodingStyle") || !strings.Contains(s, `xsi:type="xsd:string"`) || !strings.Contains(s, "<accountId") {
		t.Errorf("rpc/encoded markers missing: %s", s)
	}
}

func TestMultiRefResolution(t *testing.T) {
	resp := `<e:Envelope xmlns:e="` + xmlx.NSSoap11 + `" xmlns:xsi="` + xmlx.NSXSI + `" xmlns:xsd="` + xmlx.NSXSD + `"><e:Body>
	  <r:GetResponse xmlns:r="urn:x"><ret href="#id0"/></r:GetResponse>
	  <multiRef id="id0"><name xsi:type="xsd:string">Dracula</name><age xsi:type="xsd:int">500</age><tags href="#id1"/></multiRef>
	  <multiRef id="id1"><item>a</item><item>b</item></multiRef></e:Body></e:Envelope>`
	tool := &domain.Tool{Binding: domain.Binding{Style: "rpc"}, OutShape: &domain.XMLShape{Kind: domain.KindComplex,
		Children: []*domain.XMLShape{{Name: domain.QName{Local: "ret"}, Kind: domain.KindAny}}}}
	v, err := ParseSOAPResponse(tool, []byte(resp))
	if err != nil {
		t.Fatal(err)
	}
	ret := v.(map[string]any)["ret"].(map[string]any)
	if ret["name"] != "Dracula" || ret["age"] != int64(500) {
		t.Fatalf("multiRef not resolved/coerced: %#v", ret)
	}
	if !reflect.DeepEqual(ret["tags"].(map[string]any)["item"], []any{"a", "b"}) {
		t.Fatalf("nested href not resolved: %#v", ret["tags"])
	}
}

func TestSOAPFaults(t *testing.T) {
	f11 := `<s:Envelope xmlns:s="` + xmlx.NSSoap11 + `"><s:Body><s:Fault><faultcode>s:Server</faultcode><faultstring>boom</faultstring></s:Fault></s:Body></s:Envelope>`
	f12 := `<s:Envelope xmlns:s="` + xmlx.NSSoap12 + `"><s:Body><s:Fault><s:Code><s:Value>s:Receiver</s:Value></s:Code><s:Reason><s:Text>bad</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`
	for in, want := range map[string]string{f11: "boom", f12: "bad"} {
		_, err := ParseSOAPResponse(&domain.Tool{}, []byte(in))
		var f *Fault
		if !errors.As(err, &f) || f.String != want {
			t.Errorf("want fault %q, got %v", want, err)
		}
	}
}

func TestXMLRPCFaultAndHints(t *testing.T) {
	_, err := DecodeXMLRPCResponse(EncodeXMLRPCFault(7, "nope"))
	var f *Fault
	if !errors.As(err, &f) || f.Code != "7" || f.String != "nope" {
		t.Fatalf("fault: %v", err)
	}
	body := string(EncodeXMLRPCCall("m", []any{"2026-01-02T03:04:05Z", float64(3)}, []map[string]any{{"format": "date-time"}, {"type": "number"}}))
	if !strings.Contains(body, "<dateTime.iso8601>20260102T03:04:05</dateTime.iso8601>") || !strings.Contains(body, "<double>3</double>") {
		t.Errorf("hints ignored: %s", body)
	}
}

// ---------- property tests ----------

func genText(t *rapid.T, label string) string {
	// printable ASCII incl. XML-special characters; no leading/trailing space.
	return rapid.StringMatching(`[A-Za-z0-9<>&"' ,.;:_-]{0,12}[A-Za-z0-9<>&]`).Draw(t, label)
}

func genShapeValue(t *rapid.T, depth int, name string) (*domain.XMLShape, any) {
	kind := rapid.IntRange(0, 4).Draw(t, name+"_kind")
	if depth <= 0 && kind > 3 {
		kind = 0
	}
	q := domain.QName{Space: tns, Local: name}
	switch kind {
	case 0:
		return &domain.XMLShape{Name: q, Kind: domain.KindSimple, XSDType: domain.QName{Local: "string"}, Qualified: true}, genText(t, name+"_s")
	case 1:
		return &domain.XMLShape{Name: q, Kind: domain.KindSimple, XSDType: domain.QName{Local: "long"}, Qualified: true}, rapid.Int64().Draw(t, name+"_i")
	case 2:
		return &domain.XMLShape{Name: q, Kind: domain.KindSimple, XSDType: domain.QName{Local: "boolean"}, Qualified: true}, rapid.Bool().Draw(t, name+"_b")
	case 3:
		return &domain.XMLShape{Name: q, Kind: domain.KindSimple, XSDType: domain.QName{Local: "double"}, Qualified: true},
			float64(rapid.IntRange(-1000, 1000).Draw(t, name+"_d")) + 0.5
	}
	// complex
	n := rapid.IntRange(1, 3).Draw(t, name+"_n")
	sh := &domain.XMLShape{Name: q, Kind: domain.KindComplex, Qualified: true}
	obj := map[string]any{}
	for i := 0; i < n; i++ {
		cn := fmt.Sprintf("f%d", i)
		if rapid.Bool().Draw(t, cn+"_arr") {
			item, _ := genShapeValue(t, depth-1, cn)
			cnt := rapid.IntRange(1, 3).Draw(t, cn+"_cnt")
			var arr []any
			for k := 0; k < cnt; k++ {
				arr = append(arr, regen(t, item, fmt.Sprintf("%s_%d", cn, k)))
			}
			sh.Children = append(sh.Children, &domain.XMLShape{Name: item.Name, Kind: domain.KindArray, Item: item, Qualified: true})
			obj[cn] = arr
			continue
		}
		c, v := genShapeValue(t, depth-1, cn)
		sh.Children = append(sh.Children, c)
		if rapid.Bool().Draw(t, cn+"_present") {
			obj[cn] = v
		}
	}
	return sh, obj
}

// regen draws a fresh value that conforms to shape sh.
func regen(t *rapid.T, sh *domain.XMLShape, label string) any {
	switch sh.Kind {
	case domain.KindSimple:
		switch sh.XSDType.Local {
		case "long":
			return rapid.Int64().Draw(t, label)
		case "boolean":
			return rapid.Bool().Draw(t, label)
		case "double":
			return float64(rapid.IntRange(-1000, 1000).Draw(t, label)) + 0.5
		}
		return genText(t, label)
	case domain.KindComplex:
		obj := map[string]any{}
		for _, c := range sh.Children {
			if rapid.Bool().Draw(t, label+"_"+c.Name.Local) {
				if c.Kind == domain.KindArray {
					obj[c.Name.Local] = []any{regen(t, c.Item, label+"_"+c.Name.Local+"_0")}
				} else {
					obj[c.Name.Local] = regen(t, c, label+"_"+c.Name.Local)
				}
			}
		}
		return obj
	}
	return nil
}

// P2: SOAP body round trip — Unmarshal(Marshal(v)) == v.
func TestPropSOAPRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sh, v := genShapeValue(t, 3, "Root")
		if sh.Kind != domain.KindComplex {
			sh = &domain.XMLShape{Name: domain.QName{Space: tns, Local: "Root"}, Kind: domain.KindComplex, Qualified: true, Children: []*domain.XMLShape{sh}}
			v = map[string]any{sh.Children[0].Name.Local: v}
		}
		obj, _ := v.(map[string]any)
		els, err := buildElems(sh, obj, false)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		env := xmlx.NewElem(xmlx.NSSoap11, "Envelope")
		env.Add(xmlx.NewElem(xmlx.NSSoap11, "Body")).Add(els[0])
		root, err := xmlx.ParseBytes(env.Marshal())
		if err != nil {
			t.Fatalf("generated XML does not parse: %v\n%s", err, env.Marshal())
		}
		got := unmarshal(sh, root.Child("Body").Children[0], newCtx(root), 0)
		if !reflect.DeepEqual(got, v) {
			t.Fatalf("round trip mismatch\n in: %#v\nout: %#v\nxml: %s", v, got, env.Marshal())
		}
	})
}

func genXRValue(t *rapid.T, depth int, label string) any {
	k := rapid.IntRange(0, 6).Draw(t, label+"_k")
	if depth <= 0 && k > 4 {
		k = 0
	}
	switch k {
	case 0:
		return rapid.StringMatching(`[ -~]{0,16}`).Draw(t, label+"_s")
	case 1:
		return rapid.Int64().Draw(t, label+"_i")
	case 2:
		return rapid.Bool().Draw(t, label+"_b")
	case 3:
		return float64(rapid.IntRange(-9999, 9999).Draw(t, label+"_d")) + 0.25
	case 4:
		return nil
	case 5:
		n := rapid.IntRange(0, 3).Draw(t, label+"_n")
		a := []any{}
		for i := 0; i < n; i++ {
			a = append(a, genXRValue(t, depth-1, fmt.Sprintf("%s_%d", label, i)))
		}
		return a
	}
	n := rapid.IntRange(0, 3).Draw(t, label+"_m")
	m := map[string]any{}
	for i := 0; i < n; i++ {
		m[fmt.Sprintf("k%d", i)] = genXRValue(t, depth-1, fmt.Sprintf("%s_%d", label, i))
	}
	return m
}

// P3: XML-RPC Decode(Encode(args)) == args.
func TestPropXMLRPCRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(0, 4).Draw(t, "n")
		var params []any
		for i := 0; i < n; i++ {
			params = append(params, genXRValue(t, 3, fmt.Sprintf("p%d", i)))
		}
		name, got, err := DecodeXMLRPCCall(EncodeXMLRPCCall("a.b", params, nil))
		if err != nil || name != "a.b" {
			t.Fatalf("decode: %v %q", err, name)
		}
		if len(params) == 0 {
			params = nil
		}
		if !reflect.DeepEqual(got, params) {
			t.Fatalf("mismatch\n in: %#v\nout: %#v", params, got)
		}
	})
}

// P7: any fault (SOAP 1.1/1.2, XML-RPC) yields *Fault and never panics; garbage never panics.
func TestPropFaultsNeverPanic(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		msg := genText(t, "msg")
		code := rapid.IntRange(-40000, 40000).Draw(t, "code")
		docs := [][]byte{
			[]byte(`<s:Envelope xmlns:s="` + xmlx.NSSoap11 + `"><s:Body><s:Fault><faultcode>c</faultcode><faultstring>` + xmlEsc(msg) + `</faultstring></s:Fault></s:Body></s:Envelope>`),
			[]byte(`<s:Envelope xmlns:s="` + xmlx.NSSoap12 + `"><s:Body><s:Fault><s:Code><s:Value>c</s:Value></s:Code><s:Reason><s:Text>` + xmlEsc(msg) + `</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`),
		}
		for _, d := range docs {
			_, err := ParseSOAPResponse(&domain.Tool{}, d)
			var f *Fault
			if !errors.As(err, &f) {
				t.Fatalf("expected fault, got %v", err)
			}
		}
		_, err := DecodeXMLRPCResponse(EncodeXMLRPCFault(code, msg))
		var f *Fault
		if !errors.As(err, &f) || f.String != msg {
			t.Fatalf("xmlrpc fault: %v (want %q)", err, msg)
		}
		garbage := rapid.SliceOf(rapid.Byte()).Draw(t, "garbage")
		_, _ = ParseSOAPResponse(&domain.Tool{}, garbage)
		_, _ = DecodeXMLRPCResponse(garbage)
	})
}

func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
}
