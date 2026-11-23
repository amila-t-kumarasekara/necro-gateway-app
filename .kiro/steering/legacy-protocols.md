# Legacy protocol cheat-sheet
## SOAP
| | 1.1 | 1.2 |
|---|---|---|
| Envelope ns | `http://schemas.xmlsoap.org/soap/envelope/` | `http://www.w3.org/2003/05/soap-envelope` |
| Content-Type | `text/xml; charset=utf-8` + `SOAPAction: "<action>"` | `application/soap+xml; charset=utf-8; action="<action>"` |
| Fault | `faultcode`/`faultstring`/`detail` | `Code/Value`, `Reason/Text`, `Detail` |

Style/use matrix: document/literal (wrapped = one element part named after the operation → unwrap it; bare = each part is a body child), rpc/literal, rpc/encoded (`xsi:type` on every value, `soapenc:Array`, **multiRef** `href="#id"` responses from Axis 1).
`xsd:sequence` order matters: always marshal using the XML shape tree, never JSON key order.
## XML-RPC
Types: int/i4/i8, double, boolean, string, dateTime.iso8601, base64, array, struct, nil (extension). Faults carry `faultCode` + `faultString` (`-32601` = method not found).
Introspection: `system.listMethods`, `system.methodSignature`, `system.methodHelp`, `system.multicall`.
## Fixtures
#[[file:testdata/wsdl/crypt-bank.wsdl]]
#[[file:testdata/wsdl/calculator.wsdl]]
