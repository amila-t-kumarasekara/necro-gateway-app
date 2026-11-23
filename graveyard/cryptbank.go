package main

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"necro-gateway/internal/xmlx"
)

// Crypt Bank: SOAP 1.1, rpc/encoded, Axis-1 style multiRef responses.

type account struct {
	ID, Customer string
	Balance      float64
	Txns         []txn
}

type txn struct {
	ID         int
	Date, Memo string
	Amount     float64
}

type customer struct {
	ID, Name, Address string
	Tags              []string
}

var (
	bankMu    sync.Mutex
	accounts  = map[string]*account{}
	customers = map[string]*customer{}
)

func init() {
	accounts["666"] = &account{ID: "666", Customer: "C-1", Balance: 1234.50, Txns: []txn{
		{1, "1998-10-31T23:59:00Z", "Opening deposit from the great beyond", 1000},
		{2, "1999-01-01T00:00:00Z", "Y2K contingency fund", 500},
		{3, "2001-09-09T09:09:09Z", "Coffin lease payment", -265.50},
	}}
	accounts["13"] = &account{ID: "13", Customer: "C-2", Balance: 42.00, Txns: []txn{{1, "2004-04-13T13:13:13Z", "Black cat insurance", 42}}}
	customers["C-1"] = &customer{"C-1", "Count Dracula", "1 Castle Road, Transylvania", []string{"vip", "nocturnal"}}
	customers["C-2"] = &customer{"C-2", "Morticia Addams", "0001 Cemetery Lane", []string{"gold"}}
}

const bankNS = "urn:cryptbank"

func bankWSDL(host string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<wsdl:definitions name="CryptBank" targetNamespace="urn:cryptbank"
  xmlns:tns="urn:cryptbank" xmlns:wsdl="http://schemas.xmlsoap.org/wsdl/"
  xmlns:soap="http://schemas.xmlsoap.org/wsdl/soap/" xmlns:xsd="http://www.w3.org/2001/XMLSchema"
  xmlns:soapenc="http://schemas.xmlsoap.org/soap/encoding/">
 <wsdl:types>
  <xsd:schema targetNamespace="urn:cryptbank">
   <xsd:complexType name="Transaction"><xsd:sequence>
     <xsd:element name="id" type="xsd:int"/><xsd:element name="date" type="xsd:string"/>
     <xsd:element name="memo" type="xsd:string"/><xsd:element name="amount" type="xsd:double"/>
   </xsd:sequence></xsd:complexType>
   <xsd:complexType name="ArrayOfTransaction"><xsd:complexContent>
     <xsd:restriction base="soapenc:Array"><xsd:attribute ref="soapenc:arrayType" wsdl:arrayType="tns:Transaction[]"/></xsd:restriction>
   </xsd:complexContent></xsd:complexType>
   <xsd:complexType name="ArrayOfString"><xsd:complexContent>
     <xsd:restriction base="soapenc:Array"><xsd:attribute ref="soapenc:arrayType" wsdl:arrayType="xsd:string[]"/></xsd:restriction>
   </xsd:complexContent></xsd:complexType>
   <xsd:complexType name="Customer"><xsd:sequence>
     <xsd:element name="id" type="xsd:string"/><xsd:element name="name" type="xsd:string"/>
     <xsd:element name="address" type="xsd:string"/><xsd:element name="tags" type="tns:ArrayOfString"/>
   </xsd:sequence></xsd:complexType>
  </xsd:schema>
 </wsdl:types>
 <wsdl:message name="GetBalanceRequest"><wsdl:part name="accountId" type="xsd:string"/></wsdl:message>
 <wsdl:message name="GetBalanceResponse"><wsdl:part name="GetBalanceReturn" type="xsd:double"/></wsdl:message>
 <wsdl:message name="ListTransactionsRequest"><wsdl:part name="accountId" type="xsd:string"/><wsdl:part name="from" type="xsd:string"/><wsdl:part name="to" type="xsd:string"/></wsdl:message>
 <wsdl:message name="ListTransactionsResponse"><wsdl:part name="ListTransactionsReturn" type="tns:ArrayOfTransaction"/></wsdl:message>
 <wsdl:message name="TransferRequest"><wsdl:part name="fromAccount" type="xsd:string"/><wsdl:part name="toAccount" type="xsd:string"/><wsdl:part name="amount" type="xsd:double"/></wsdl:message>
 <wsdl:message name="TransferResponse"><wsdl:part name="TransferReturn" type="xsd:string"/></wsdl:message>
 <wsdl:message name="GetCustomerRequest"><wsdl:part name="customerId" type="xsd:string"/></wsdl:message>
 <wsdl:message name="GetCustomerResponse"><wsdl:part name="GetCustomerReturn" type="tns:Customer"/></wsdl:message>
 <wsdl:portType name="CryptBank">
  <wsdl:operation name="GetBalance"><wsdl:documentation>Current balance of an account.</wsdl:documentation><wsdl:input message="tns:GetBalanceRequest"/><wsdl:output message="tns:GetBalanceResponse"/></wsdl:operation>
  <wsdl:operation name="ListTransactions"><wsdl:documentation>Transactions between two ISO dates (empty = all).</wsdl:documentation><wsdl:input message="tns:ListTransactionsRequest"/><wsdl:output message="tns:ListTransactionsResponse"/></wsdl:operation>
  <wsdl:operation name="Transfer"><wsdl:documentation>Move money between accounts. Irreversible.</wsdl:documentation><wsdl:input message="tns:TransferRequest"/><wsdl:output message="tns:TransferResponse"/></wsdl:operation>
  <wsdl:operation name="GetCustomer"><wsdl:documentation>Customer master record.</wsdl:documentation><wsdl:input message="tns:GetCustomerRequest"/><wsdl:output message="tns:GetCustomerResponse"/></wsdl:operation>
 </wsdl:portType>
 <wsdl:binding name="CryptBankSoapBinding" type="tns:CryptBank">
  <soap:binding style="rpc" transport="http://schemas.xmlsoap.org/soap/http"/>` +
		bankBindingOp("GetBalance") + bankBindingOp("ListTransactions") + bankBindingOp("Transfer") + bankBindingOp("GetCustomer") + `
 </wsdl:binding>
 <wsdl:service name="CryptBankService"><wsdl:port name="CryptBank" binding="tns:CryptBankSoapBinding">
  <soap:address location="http://` + host + `/CryptBank"/></wsdl:port></wsdl:service>
</wsdl:definitions>`
}

func bankBindingOp(op string) string {
	return `
  <wsdl:operation name="` + op + `"><soap:operation soapAction="urn:cryptbank#` + op + `"/>
   <wsdl:input><soap:body use="encoded" namespace="urn:cryptbank" encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"/></wsdl:input>
   <wsdl:output><soap:body use="encoded" namespace="urn:cryptbank" encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"/></wsdl:output>
  </wsdl:operation>`
}

const encEnvOpen = `<?xml version="1.0" encoding="UTF-8"?>
<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:soapenc="http://schemas.xmlsoap.org/soap/encoding/"><soapenv:Body>`
const encEnvClose = `</soapenv:Body></soapenv:Envelope>`

func soap11Fault(w http.ResponseWriter, code, msg string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(500)
	fmt.Fprintf(w, `<?xml version="1.0"?><soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body><soapenv:Fault><faultcode>%s</faultcode><faultstring>%s</faultstring><detail><reason>haunted</reason></detail></soapenv:Fault></soapenv:Body></soapenv:Envelope>`,
		html.EscapeString(code), html.EscapeString(msg))
}

func cryptBankHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if _, ok := r.URL.Query()["wsdl"]; ok || r.URL.RawQuery == "WSDL" {
			w.Header().Set("Content-Type", "text/xml; charset=utf-8")
			io.WriteString(w, bankWSDL(r.Host))
			return
		}
		http.Error(w, "Crypt Bank SOAP endpoint. Append ?wsdl", 200)
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	root, err := xmlx.ParseBytes(body)
	if err != nil || root.Child("Body") == nil || len(root.Child("Body").Children) == 0 {
		soap11Fault(w, "soapenv:Client", "malformed envelope")
		return
	}
	op := root.Child("Body").Children[0]
	arg := func(n string) string {
		if c := op.Child(n); c != nil {
			return strings.TrimSpace(c.Text)
		}
		return ""
	}
	bankMu.Lock()
	defer bankMu.Unlock()
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	open := func(name string) string {
		return `<ns1:` + name + `Response xmlns:ns1="urn:cryptbank" soapenv:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`
	}
	switch op.Local {
	case "GetBalance":
		a := accounts[arg("accountId")]
		if a == nil {
			soap11Fault(w, "soapenv:Server.UnknownAccount", "no such account: "+arg("accountId"))
			return
		}
		fmt.Fprint(w, encEnvOpen, open("GetBalance"), `<GetBalanceReturn xsi:type="xsd:double">`, strconv.FormatFloat(a.Balance, 'f', 2, 64),
			`</GetBalanceReturn></ns1:GetBalanceResponse>`, encEnvClose)
	case "ListTransactions":
		a := accounts[arg("accountId")]
		if a == nil {
			soap11Fault(w, "soapenv:Server.UnknownAccount", "no such account: "+arg("accountId"))
			return
		}
		from, to := arg("from"), arg("to")
		var sel []txn
		for _, t := range a.Txns {
			if (from == "" || t.Date >= from) && (to == "" || t.Date <= to+"~") {
				sel = append(sel, t)
			}
		}
		var sb strings.Builder
		sb.WriteString(encEnvOpen + open("ListTransactions") + `<ListTransactionsReturn href="#id0"/></ns1:ListTransactionsResponse>`)
		fmt.Fprintf(&sb, `<multiRef id="id0" soapenc:root="0" soapenv:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/" xsi:type="soapenc:Array" soapenc:arrayType="ns2:Transaction[%d]" xmlns:ns2="urn:cryptbank">`, len(sel))
		for i := range sel {
			fmt.Fprintf(&sb, `<item href="#id%d"/>`, i+1)
		}
		sb.WriteString(`</multiRef>`)
		for i, t := range sel {
			fmt.Fprintf(&sb, `<multiRef id="id%d" soapenc:root="0" soapenv:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/" xsi:type="ns3:Transaction" xmlns:ns3="urn:cryptbank"><id xsi:type="xsd:int">%d</id><date xsi:type="xsd:string">%s</date><memo xsi:type="xsd:string">%s</memo><amount xsi:type="xsd:double">%.2f</amount></multiRef>`,
				i+1, t.ID, t.Date, html.EscapeString(t.Memo), t.Amount)
		}
		sb.WriteString(encEnvClose)
		io.WriteString(w, sb.String())
	case "Transfer":
		f, t := accounts[arg("fromAccount")], accounts[arg("toAccount")]
		amt, err := strconv.ParseFloat(arg("amount"), 64)
		switch {
		case f == nil || t == nil:
			soap11Fault(w, "soapenv:Server.UnknownAccount", "unknown source or destination account")
			return
		case err != nil || amt <= 0:
			soap11Fault(w, "soapenv:Client", "amount must be a positive number")
			return
		case f.Balance < amt:
			soap11Fault(w, "soapenv:Server.InsufficientFunds", fmt.Sprintf("balance %.2f is less than %.2f", f.Balance, amt))
			return
		}
		f.Balance -= amt
		t.Balance += amt
		f.Txns = append(f.Txns, txn{len(f.Txns) + 1, "2026-11-23T00:00:00Z", "Transfer to " + t.ID, -amt})
		t.Txns = append(t.Txns, txn{len(t.Txns) + 1, "2026-11-23T00:00:00Z", "Transfer from " + f.ID, amt})
		fmt.Fprint(w, encEnvOpen, open("Transfer"), `<TransferReturn xsi:type="xsd:string">`,
			html.EscapeString(fmt.Sprintf("OK: moved %.2f from %s to %s", amt, f.ID, t.ID)), `</TransferReturn></ns1:TransferResponse>`, encEnvClose)
	case "GetCustomer":
		c := customers[arg("customerId")]
		if c == nil {
			soap11Fault(w, "soapenv:Server.UnknownCustomer", "no such customer")
			return
		}
		var sb strings.Builder
		sb.WriteString(encEnvOpen + open("GetCustomer") + `<GetCustomerReturn href="#id0"/></ns1:GetCustomerResponse>`)
		fmt.Fprintf(&sb, `<multiRef id="id0" soapenc:root="0" xsi:type="ns2:Customer" xmlns:ns2="urn:cryptbank"><id xsi:type="xsd:string">%s</id><name xsi:type="xsd:string">%s</name><address xsi:type="xsd:string">%s</address><tags href="#id1"/></multiRef>`,
			c.ID, html.EscapeString(c.Name), html.EscapeString(c.Address))
		fmt.Fprintf(&sb, `<multiRef id="id1" soapenc:root="0" xsi:type="soapenc:Array" soapenc:arrayType="xsd:string[%d]">`, len(c.Tags))
		for _, t := range c.Tags {
			fmt.Fprintf(&sb, `<item>%s</item>`, html.EscapeString(t))
		}
		sb.WriteString(`</multiRef>` + encEnvClose)
		io.WriteString(w, sb.String())
	default:
		soap11Fault(w, "soapenv:Client", "unknown operation "+op.Local)
	}
}
