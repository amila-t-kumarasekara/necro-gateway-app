package soap

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"necro-gateway/internal/domain"

	"pgregory.net/rapid"
)

func memFetch(docs map[string]string, counts map[string]int) Fetch {
	return func(_ context.Context, u string) ([]byte, error) {
		counts[u]++
		d, ok := docs[u]
		if !ok {
			return nil, fmt.Errorf("404 %s", u)
		}
		return []byte(d), nil
	}
}

const xsdNS = `xmlns:xsd="http://www.w3.org/2001/XMLSchema"`

func TestLocateOrder(t *testing.T) {
	wsdl := `<definitions xmlns="http://schemas.xmlsoap.org/wsdl/"/>`
	var tried []string
	get := func(_ context.Context, u string) ([]byte, int, error) {
		tried = append(tried, u)
		if strings.HasSuffix(u, "?singleWsdl") {
			return []byte(wsdl), 200, nil
		}
		return []byte("<html/>"), 200, nil
	}
	l, err := Locate(context.Background(), get, "http://h/svc.asmx", nil)
	if err != nil || !strings.HasSuffix(l.URL, "?singleWsdl") {
		t.Fatalf("locate: %v %v", l, err)
	}
	want := []string{"http://h/svc.asmx", "http://h/svc.asmx?wsdl", "http://h/svc.asmx?WSDL", "http://h/svc.asmx?singleWsdl"}
	if strings.Join(tried, ",") != strings.Join(want, ",") {
		t.Errorf("probe order %v, want %v", tried, want)
	}
}

func TestLocateFailureListsAttempts(t *testing.T) {
	get := func(context.Context, string) ([]byte, int, error) { return nil, 404, nil }
	_, err := Locate(context.Background(), get, "http://h/x", nil)
	if err == nil || !strings.Contains(err.Error(), "?singleWsdl") || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("error should list every attempt: %v", err)
	}
}

func TestImportLimits(t *testing.T) {
	// a chain deeper than MaxImportDepth must abort with a descriptive error
	docs := map[string]string{}
	for i := 0; i <= MaxImportDepth+3; i++ {
		docs[fmt.Sprintf("http://h/%d.xsd", i)] = fmt.Sprintf(`<xsd:schema %s><xsd:import schemaLocation="%d.xsd" namespace="urn:%d"/></xsd:schema>`, xsdNS, i+1, i+1)
	}
	docs["http://h/w.wsdl"] = `<definitions xmlns="http://schemas.xmlsoap.org/wsdl/"><types><xsd:schema ` + xsdNS + `><xsd:import schemaLocation="0.xsd" namespace="urn:0"/></xsd:schema></types></definitions>`
	r := NewResolver(memFetch(docs, map[string]int{}))
	err := r.LoadWSDL(context.Background(), "http://h/w.wsdl")
	if err == nil || !strings.Contains(err.Error(), "depth") {
		t.Fatalf("expected depth error, got %v", err)
	}
}

// P6: for any import graph (including cycles), each URL is fetched at most once.
func TestPropEachURLFetchedOnce(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 12).Draw(t, "n")
		docs := map[string]string{}
		for i := 0; i < n; i++ {
			var imps strings.Builder
			edges := rapid.SliceOfN(rapid.IntRange(0, n-1), 0, 4).Draw(t, fmt.Sprintf("edges%d", i))
			for _, e := range edges {
				fmt.Fprintf(&imps, `<xsd:import schemaLocation="s%d.xsd" namespace="urn:s%d"/>`, e, e)
			}
			kind := rapid.SampledFrom([]string{"import", "include"}).Draw(t, "kind")
			_ = kind
			docs[fmt.Sprintf("http://h/s%d.xsd", i)] = fmt.Sprintf(`<xsd:schema %s targetNamespace="urn:s%d">%s</xsd:schema>`, xsdNS, i, imps.String())
		}
		docs["http://h/root.wsdl"] = `<definitions xmlns="http://schemas.xmlsoap.org/wsdl/"><types><xsd:schema ` + xsdNS + `><xsd:import schemaLocation="s0.xsd" namespace="urn:s0"/></xsd:schema></types></definitions>`
		counts := map[string]int{}
		r := NewResolver(memFetch(docs, counts))
		if err := r.LoadWSDL(context.Background(), "http://h/root.wsdl"); err != nil {
			t.Fatalf("load: %v", err)
		}
		for u, c := range counts {
			if c > 1 {
				t.Fatalf("%s fetched %d times", u, c)
			}
		}
		for u, c := range r.Fetched {
			if c > 1 {
				t.Fatalf("resolver recorded %d fetches of %s", c, u)
			}
		}
	})
}

func wsdlFor(ops []string) string {
	var msgs, pt, b11, b12 strings.Builder
	for _, o := range ops {
		fmt.Fprintf(&msgs, `<message name="%sIn"><part name="parameters" element="tns:%s"/></message><message name="%sOut"><part name="parameters" element="tns:%sResponse"/></message>`, o, o, o, o)
		fmt.Fprintf(&pt, `<operation name="%s"><input message="tns:%sIn"/><output message="tns:%sOut"/></operation>`, o, o, o)
		fmt.Fprintf(&b11, `<operation name="%s"><soap:operation soapAction="a/%s"/><input><soap:body use="literal"/></input><output><soap:body use="literal"/></output></operation>`, o, o)
		fmt.Fprintf(&b12, `<operation name="%s"><soap12:operation soapAction="a/%s"/><input><soap12:body use="literal"/></input><output><soap12:body use="literal"/></output></operation>`, o, o)
	}
	var els strings.Builder
	for _, o := range ops {
		fmt.Fprintf(&els, `<xsd:element name="%s"><xsd:complexType><xsd:sequence><xsd:element name="x" type="xsd:int"/></xsd:sequence></xsd:complexType></xsd:element><xsd:element name="%sResponse"><xsd:complexType><xsd:sequence><xsd:element name="r" type="xsd:string"/></xsd:sequence></xsd:complexType></xsd:element>`, o, o)
	}
	return `<definitions xmlns="http://schemas.xmlsoap.org/wsdl/" xmlns:soap="http://schemas.xmlsoap.org/wsdl/soap/" xmlns:soap12="http://schemas.xmlsoap.org/wsdl/soap12/" ` + xsdNS + ` xmlns:tns="urn:p" targetNamespace="urn:p">
<types><xsd:schema targetNamespace="urn:p" elementFormDefault="qualified">` + els.String() + `</xsd:schema></types>` + msgs.String() +
		`<portType name="PT">` + pt.String() + `</portType>
<binding name="B11" type="tns:PT"><soap:binding style="document" transport="http://schemas.xmlsoap.org/soap/http"/>` + b11.String() + `</binding>
<binding name="B12" type="tns:PT"><soap12:binding style="document" transport="http://schemas.xmlsoap.org/soap/http"/>` + b12.String() + `</binding>
<service name="S"><port name="P11" binding="tns:B11"><soap:address location="http://h/s"/></port><port name="P12" binding="tns:B12"><soap12:address location="http://h/s12"/></port></service></definitions>`
}

var nameRE = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// P4: tool count == unique operations; names unique and valid; SOAP 1.1 preferred.
func TestPropToolPerOperation(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ops := rapid.SliceOfNDistinct(rapid.StringMatching(`[A-Z][A-Za-z0-9]{0,40}`), 1, 8, func(s string) string { return strings.ToLower(s) }).Draw(t, "ops")
		r := NewResolver(memFetch(map[string]string{"http://h/w": wsdlFor(ops)}, map[string]int{}))
		if err := r.LoadWSDL(context.Background(), "http://h/w"); err != nil {
			t.Fatal(err)
		}
		d, err := Describe(r, "svc", "http://h/s")
		if err != nil {
			t.Fatal(err)
		}
		if len(d.Tools) != len(ops) {
			t.Fatalf("%d tools for %d operations (warnings: %v)", len(d.Tools), len(ops), d.Warnings)
		}
		seen := map[string]bool{}
		for _, tool := range d.Tools {
			if seen[tool.Name] || !nameRE.MatchString(tool.Name) {
				t.Fatalf("bad/duplicate tool name %q", tool.Name)
			}
			seen[tool.Name] = true
			if tool.Binding.SOAPVersion != "1.1" {
				t.Fatalf("expected SOAP 1.1 to win dedupe, got %s", tool.Binding.SOAPVersion)
			}
		}
		if d.Endpoint != "http://h/s" {
			t.Fatalf("endpoint %q", d.Endpoint)
		}
	})
}

func TestWrappedUnwrapAndDocs(t *testing.T) {
	r := NewResolver(memFetch(map[string]string{"http://h/w": wsdlFor([]string{"Add"})}, map[string]int{}))
	_ = r.LoadWSDL(context.Background(), "http://h/w")
	d, err := Describe(r, "calc", "")
	if err != nil {
		t.Fatal(err)
	}
	tool := d.Tools[0]
	if !tool.Binding.Wrapped || !strings.Contains(string(tool.InputSchema), `"x"`) || strings.Contains(string(tool.InputSchema), `"Add"`) {
		t.Errorf("wrapper not unwrapped: %s", tool.InputSchema)
	}
	if tool.Name != domain.ToolName("calc", "Add") {
		t.Errorf("name %s", tool.Name)
	}
}
