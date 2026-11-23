// Package domain holds the core types shared by every Necro-Gateway package.
// It imports nothing from the rest of the module.
package domain

import (
	"encoding/json"
	"time"
)

// Protocol identifies a legacy wire protocol.
type Protocol string

// Supported protocols.
const (
	ProtocolSOAP   Protocol = "soap"
	ProtocolXMLRPC Protocol = "xmlrpc"
)

// AuthConfig configures upstream authentication for a service.
type AuthConfig struct {
	Type     string `json:"type"` // basic | wsse | header
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Header   string `json:"header,omitempty"`
	Value    string `json:"value,omitempty"`
}

// LogEntry is one line of the discovery log.
type LogEntry struct {
	At      time.Time `json:"at"`
	Level   string    `json:"level"` // info | warn | error
	Message string    `json:"message"`
}

// Service is a registered legacy endpoint.
type Service struct {
	ID           string      `json:"id"`
	Slug         string      `json:"slug"`
	Name         string      `json:"name"`
	Protocol     Protocol    `json:"protocol"`
	SourceURL    string      `json:"sourceUrl"`
	WSDLURL      string      `json:"wsdlUrl,omitempty"`
	Endpoint     string      `json:"endpoint"`
	Auth         *AuthConfig `json:"auth,omitempty"`
	ReadOnly     bool        `json:"readOnly"`
	Status       string      `json:"status"` // discovering | alive | dead | error
	Era          string      `json:"era,omitempty"`
	DiscoveredAt time.Time   `json:"discoveredAt"`
	Log          []LogEntry  `json:"discoveryLog,omitempty"`
	Tools        []*Tool     `json:"tools,omitempty"`
}

// ToolAnnotations mirrors MCP tool annotations.
type ToolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint,omitempty"`
	DestructiveHint bool `json:"destructiveHint,omitempty"`
	IdempotentHint  bool `json:"idempotentHint,omitempty"`
}

// Tool is one callable legacy operation.
type Tool struct {
	Name         string          `json:"name"`
	ServiceSlug  string          `json:"service"`
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
	Annotations  ToolAnnotations `json:"annotations"`
	Binding      Binding         `json:"binding"`
	InShape      *XMLShape       `json:"inShape,omitempty"`
	OutShape     *XMLShape       `json:"outShape,omitempty"`
	Source       string          `json:"source"` // wsdl | introspection | llm | docs | manifest
	Enabled      bool            `json:"enabled"`
}

// Binding describes how to call a tool on the wire.
type Binding struct {
	SOAPVersion   string   `json:"soapVersion,omitempty"` // 1.1 | 1.2
	Style         string   `json:"style,omitempty"`       // document | rpc
	Use           string   `json:"use,omitempty"`         // literal | encoded
	Wrapped       bool     `json:"wrapped,omitempty"`
	SOAPAction    string   `json:"soapAction,omitempty"`
	OperationName string   `json:"operationName,omitempty"`
	OperationNS   string   `json:"operationNs,omitempty"`
	InputParts    []Part   `json:"inputParts,omitempty"`
	OutputParts   []Part   `json:"outputParts,omitempty"`
	MethodName    string   `json:"methodName,omitempty"` // XML-RPC
	ParamOrder    []string `json:"paramOrder,omitempty"`
}

// Part is a WSDL message part.
type Part struct {
	Name    string `json:"name"`
	Element *QName `json:"element,omitempty"`
	Type    *QName `json:"type,omitempty"`
}

// QName is a namespace-qualified name.
type QName struct {
	Space string `json:"space"`
	Local string `json:"local"`
}

// Shape kinds.
const (
	KindSimple  = "simple"
	KindComplex = "complex"
	KindArray   = "array"
	KindAny     = "any"
)

// XMLShape is the ordered XML structure that accompanies a JSON Schema. The
// invoker uses it to build correctly ordered XML and to coerce response types.
type XMLShape struct {
	Name      QName       `json:"name"`
	Key       string      `json:"key,omitempty"` // JSON property name (defaults to Name.Local)
	Kind      string      `json:"kind"`
	XSDType   QName       `json:"xsdType,omitempty"`
	Attr      bool        `json:"attr,omitempty"`
	Qualified bool        `json:"qualified,omitempty"`
	SoapArray bool        `json:"soapArray,omitempty"`
	Nillable  bool        `json:"nillable,omitempty"`
	Children  []*XMLShape `json:"children,omitempty"`
	Item      *XMLShape   `json:"item,omitempty"`
}

// JSONKey returns the JSON property name for this shape.
func (s *XMLShape) JSONKey() string {
	if s.Key != "" {
		return s.Key
	}
	if s.Attr {
		return "@" + s.Name.Local
	}
	return s.Name.Local
}

// ParamSpec describes one XML-RPC parameter.
type ParamSpec struct {
	Name     string `json:"name" yaml:"name"`
	Type     string `json:"type" yaml:"type"`
	Required *bool  `json:"required,omitempty" yaml:"required,omitempty"`
}

// MethodSpec describes an XML-RPC method obtained from a manifest, docs or an LLM.
type MethodSpec struct {
	Name        string      `json:"name" yaml:"name"`
	Description string      `json:"description" yaml:"description"`
	Params      []ParamSpec `json:"params" yaml:"params"`
	Returns     string      `json:"returns" yaml:"returns"`
}
