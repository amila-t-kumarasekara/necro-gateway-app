package main

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"sync"

	"necro-gateway/internal/xmlx"
)

// Haunted Hotel: SOAP 1.2, document/literal wrapped, WCF-style split WSDL/XSD
// imports, enums, choice, and type inheritance.

const (
	hotelContractNS = "urn:hotel:contract"
	hotelTypesNS    = "urn:hotel:types"
	hotelModelNS    = "urn:hotel:model"
)

type room struct {
	ID       int
	Number   string
	Type     string
	Nightly  string // choice: nightly rate or package price
	Package  string
	Amenity  []string
	Occupied map[string]bool
}

type booking struct {
	ID, RoomID                             int
	BookingID, Guest, CheckIn, Out, Status string
}

var (
	hotelMu sync.Mutex
	rooms   = []*room{
		{1, "13", "Single", "66.60", "", []string{"cobwebs", "ghost-in-residence"}, nil},
		{2, "666", "Suite", "", "999.00", []string{"crypt view", "bat minibar", "coffin bed"}, nil},
		{3, "42", "Double", "113.00", "", []string{"flickering lights"}, nil},
	}
	bookings = map[string]*booking{}
	bookingN = 100
)

const xsdHead = `<?xml version="1.0" encoding="utf-8"?>`

func hotelMainWSDL(host string) string {
	return xsdHead + `
<wsdl:definitions name="HauntedHotel" targetNamespace="urn:hotel:service"
  xmlns:wsdl="http://schemas.xmlsoap.org/wsdl/" xmlns:soap12="http://schemas.xmlsoap.org/wsdl/soap12/"
  xmlns:i0="urn:hotel:contract" xmlns:tns="urn:hotel:service">
 <wsdl:import namespace="urn:hotel:contract" location="?wsdl=wsdl0"/>
 <wsdl:service name="HauntedHotelService">
  <wsdl:port name="HauntedHotelSoap12" binding="i0:HauntedHotelSoap12Binding">
   <soap12:address location="http://` + host + `/HauntedHotel"/>
  </wsdl:port>
 </wsdl:service>
</wsdl:definitions>`
}

func hotelContractWSDL() string {
	op := func(n string) string {
		return `<wsdl:operation name="` + n + `"><soap12:operation soapAction="urn:hotel/` + n + `" style="document"/>
   <wsdl:input><soap12:body use="literal"/></wsdl:input><wsdl:output><soap12:body use="literal"/></wsdl:output></wsdl:operation>`
	}
	pop := func(n, doc string) string {
		return `<wsdl:operation name="` + n + `"><wsdl:documentation>` + doc + `</wsdl:documentation>
   <wsdl:input message="i0:` + n + `In"/><wsdl:output message="i0:` + n + `Out"/></wsdl:operation>`
	}
	msg := func(n string) string {
		return `<wsdl:message name="` + n + `In"><wsdl:part name="parameters" element="t:` + n + `"/></wsdl:message>
 <wsdl:message name="` + n + `Out"><wsdl:part name="parameters" element="t:` + n + `Response"/></wsdl:message>`
	}
	return xsdHead + `
<wsdl:definitions name="HauntedHotelContract" targetNamespace="urn:hotel:contract"
  xmlns:wsdl="http://schemas.xmlsoap.org/wsdl/" xmlns:soap12="http://schemas.xmlsoap.org/wsdl/soap12/"
  xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:i0="urn:hotel:contract" xmlns:t="urn:hotel:types">
 <wsdl:types><xsd:schema targetNamespace="urn:hotel:contract/Imports">
   <xsd:import schemaLocation="?xsd=xsd0" namespace="urn:hotel:types"/>
 </xsd:schema></wsdl:types>
 ` + msg("SearchRooms") + msg("BookRoom") + msg("CancelBooking") + `
 <wsdl:portType name="HauntedHotel">` +
		pop("SearchRooms", "Find rooms of a type that are free between two dates.") +
		pop("BookRoom", "Reserve a room for a guest.") +
		pop("CancelBooking", "Cancel a booking by id.") + `
 </wsdl:portType>
 <wsdl:binding name="HauntedHotelSoap12Binding" type="i0:HauntedHotel">
  <soap12:binding transport="http://schemas.xmlsoap.org/soap/http"/>` + op("SearchRooms") + op("BookRoom") + op("CancelBooking") + `
 </wsdl:binding>
</wsdl:definitions>`
}

func hotelXSD0() string {
	return xsdHead + `
<xsd:schema elementFormDefault="qualified" targetNamespace="urn:hotel:types" xmlns:xsd="http://www.w3.org/2001/XMLSchema"
  xmlns:tns="urn:hotel:types" xmlns:m="urn:hotel:model">
 <xsd:import schemaLocation="?xsd=xsd1" namespace="urn:hotel:model"/>
 <xsd:element name="SearchRooms"><xsd:complexType><xsd:sequence>
   <xsd:element name="checkIn" type="xsd:date"/><xsd:element name="checkOut" type="xsd:date"/>
   <xsd:element name="roomType" type="m:RoomType" minOccurs="0"/>
 </xsd:sequence></xsd:complexType></xsd:element>
 <xsd:element name="SearchRoomsResponse"><xsd:complexType><xsd:sequence>
   <xsd:element name="rooms" type="m:Room" minOccurs="0" maxOccurs="unbounded"/>
 </xsd:sequence></xsd:complexType></xsd:element>
 <xsd:element name="BookRoom"><xsd:complexType><xsd:sequence>
   <xsd:element name="roomId" type="xsd:int"/><xsd:element name="guestName" type="xsd:string"/>
   <xsd:element name="checkIn" type="xsd:date"/><xsd:element name="checkOut" type="xsd:date"/>
 </xsd:sequence></xsd:complexType></xsd:element>
 <xsd:element name="BookRoomResponse"><xsd:complexType><xsd:sequence>
   <xsd:element name="booking" type="m:Booking"/>
 </xsd:sequence></xsd:complexType></xsd:element>
 <xsd:element name="CancelBooking"><xsd:complexType><xsd:sequence>
   <xsd:element name="bookingId" type="xsd:string"/>
 </xsd:sequence></xsd:complexType></xsd:element>
 <xsd:element name="CancelBookingResponse"><xsd:complexType><xsd:sequence>
   <xsd:element name="cancelled" type="xsd:boolean"/>
 </xsd:sequence></xsd:complexType></xsd:element>
</xsd:schema>`
}

func hotelXSD1() string {
	return xsdHead + `
<xsd:schema elementFormDefault="qualified" targetNamespace="urn:hotel:model" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:tns="urn:hotel:model">
 <xsd:simpleType name="RoomType"><xsd:restriction base="xsd:string">
   <xsd:enumeration value="Single"/><xsd:enumeration value="Double"/><xsd:enumeration value="Suite"/>
 </xsd:restriction></xsd:simpleType>
 <xsd:complexType name="BaseEntity"><xsd:sequence><xsd:element name="id" type="xsd:int"/></xsd:sequence></xsd:complexType>
 <xsd:complexType name="Room"><xsd:complexContent><xsd:extension base="tns:BaseEntity"><xsd:sequence>
   <xsd:element name="number" type="xsd:string"/>
   <xsd:element name="type" type="tns:RoomType"/>
   <xsd:choice>
     <xsd:element name="nightlyRate" type="xsd:decimal"/>
     <xsd:element name="packagePrice" type="xsd:decimal"/>
   </xsd:choice>
   <xsd:element name="amenities" type="xsd:string" minOccurs="0" maxOccurs="unbounded"/>
 </xsd:sequence></xsd:extension></xsd:complexContent></xsd:complexType>
 <xsd:complexType name="Booking"><xsd:complexContent><xsd:extension base="tns:BaseEntity"><xsd:sequence>
   <xsd:element name="bookingId" type="xsd:string"/><xsd:element name="roomId" type="xsd:int"/>
   <xsd:element name="guestName" type="xsd:string"/>
   <xsd:element name="checkIn" type="xsd:date"/><xsd:element name="checkOut" type="xsd:date"/>
   <xsd:element name="status" type="xsd:string"/>
 </xsd:sequence></xsd:extension></xsd:complexContent></xsd:complexType>
</xsd:schema>`
}

const env12Open = `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>`
const env12Close = `</s:Body></s:Envelope>`

func soap12Fault(w http.ResponseWriter, code, msg string) {
	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	w.WriteHeader(500)
	fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:%s</s:Value></s:Code><s:Reason><s:Text xml:lang="en">%s</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`,
		code, html.EscapeString(msg))
}

func hotelHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "text/xml; charset=utf-8")
		switch {
		case q.Get("xsd") == "xsd0":
			io.WriteString(w, hotelXSD0())
		case q.Get("xsd") == "xsd1":
			io.WriteString(w, hotelXSD1())
		case q.Get("wsdl") == "wsdl0":
			io.WriteString(w, hotelContractWSDL())
		case q.Has("wsdl"), q.Has("singleWsdl"):
			io.WriteString(w, hotelMainWSDL(r.Host))
		default:
			http.Error(w, "Haunted Hotel (SOAP 1.2). Append ?wsdl", 200)
		}
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	root, err := xmlx.ParseBytes(body)
	if err != nil || root.Child("Body") == nil || len(root.Child("Body").Children) == 0 {
		soap12Fault(w, "Sender", "malformed envelope")
		return
	}
	op := root.Child("Body").Children[0]
	arg := func(n string) string {
		if c := op.Child(n); c != nil {
			return strings.TrimSpace(c.Text)
		}
		return ""
	}
	hotelMu.Lock()
	defer hotelMu.Unlock()
	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	const T, M = `xmlns:t="urn:hotel:types" xmlns:m="urn:hotel:model"`, ""
	_ = M
	switch op.Local {
	case "SearchRooms":
		want := arg("roomType")
		var sb strings.Builder
		sb.WriteString(env12Open + `<t:SearchRoomsResponse ` + T + `>`)
		for _, rm := range rooms {
			if want != "" && rm.Type != want {
				continue
			}
			fmt.Fprintf(&sb, `<t:rooms><m:id>%d</m:id><m:number>%s</m:number><m:type>%s</m:type>`, rm.ID, rm.Number, rm.Type)
			if rm.Nightly != "" {
				fmt.Fprintf(&sb, `<m:nightlyRate>%s</m:nightlyRate>`, rm.Nightly)
			} else {
				fmt.Fprintf(&sb, `<m:packagePrice>%s</m:packagePrice>`, rm.Package)
			}
			for _, a := range rm.Amenity {
				fmt.Fprintf(&sb, `<m:amenities>%s</m:amenities>`, html.EscapeString(a))
			}
			sb.WriteString(`</t:rooms>`)
		}
		sb.WriteString(`</t:SearchRoomsResponse>` + env12Close)
		io.WriteString(w, sb.String())
	case "BookRoom":
		var rm *room
		for _, x := range rooms {
			if fmt.Sprint(x.ID) == arg("roomId") {
				rm = x
			}
		}
		if rm == nil {
			soap12Fault(w, "Sender", "no such room "+arg("roomId"))
			return
		}
		bookingN++
		b := &booking{ID: bookingN, RoomID: rm.ID, BookingID: fmt.Sprintf("BK-%d", bookingN), Guest: arg("guestName"),
			CheckIn: arg("checkIn"), Out: arg("checkOut"), Status: "CONFIRMED"}
		bookings[b.BookingID] = b
		fmt.Fprintf(w, `%s<t:BookRoomResponse %s><t:booking><m:id>%d</m:id><m:bookingId>%s</m:bookingId><m:roomId>%d</m:roomId><m:guestName>%s</m:guestName><m:checkIn>%s</m:checkIn><m:checkOut>%s</m:checkOut><m:status>%s</m:status></t:booking></t:BookRoomResponse>%s`,
			env12Open, T, b.ID, b.BookingID, b.RoomID, html.EscapeString(b.Guest), b.CheckIn, b.Out, b.Status, env12Close)
	case "CancelBooking":
		id := arg("bookingId")
		_, ok := bookings[id]
		if !ok {
			soap12Fault(w, "Sender", "unknown booking "+id)
			return
		}
		delete(bookings, id)
		fmt.Fprintf(w, `%s<t:CancelBookingResponse %s><t:cancelled>true</t:cancelled></t:CancelBookingResponse>%s`, env12Open, T, env12Close)
	default:
		soap12Fault(w, "Sender", "unknown operation "+op.Local)
	}
}
