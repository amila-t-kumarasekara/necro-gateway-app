// Package xmlrpc discovers XML-RPC services via introspection, a YAML
// manifest, or method specs extracted from documentation.
package xmlrpc

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"necro-gateway/internal/domain"

	"gopkg.in/yaml.v3"
)

// Caller invokes an XML-RPC method.
type Caller func(ctx context.Context, method string, params []any) (any, error)

// IsMethodNotFound reports whether err is the conventional "no such method" fault.
func IsMethodNotFound(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "-32601") || strings.Contains(strings.ToLower(s), "not supported") ||
		strings.Contains(strings.ToLower(s), "method not found") || strings.Contains(strings.ToLower(s), "no such method")
}

// Result of introspection.
type Result struct {
	Tools    []*domain.Tool
	Warnings []string
}

// Introspect discovers methods through system.listMethods/methodSignature/methodHelp.
func Introspect(ctx context.Context, call Caller, slug string, includeSystem bool) (*Result, error) {
	v, err := call(ctx, "system.listMethods", nil)
	if err != nil {
		return nil, fmt.Errorf("system.listMethods: %w", err)
	}
	arr := toList(v)
	var methods []string
	hasMulti := false
	for _, m := range arr {
		s, _ := m.(string)
		if s == "system.multicall" {
			hasMulti = true
		}
		if s == "" || (!includeSystem && strings.HasPrefix(s, "system.")) {
			continue
		}
		methods = append(methods, s)
	}
	sort.Strings(methods)
	if len(methods) == 0 {
		return nil, fmt.Errorf("introspection returned no methods")
	}
	type info struct {
		sig  any
		help string
	}
	infos := make([]info, len(methods))
	res := &Result{}

	if hasMulti {
		for start := 0; start < len(methods); start += 50 {
			end := start + 50
			if end > len(methods) {
				end = len(methods)
			}
			var calls []any
			for _, m := range methods[start:end] {
				calls = append(calls,
					map[string]any{"methodName": "system.methodSignature", "params": []any{m}},
					map[string]any{"methodName": "system.methodHelp", "params": []any{m}})
			}
			out, err := call(ctx, "system.multicall", []any{calls})
			ol := toList(out)
			if err != nil || len(ol) != len(calls) {
				res.Warnings = append(res.Warnings, "system.multicall failed; falling back to sequential calls")
				hasMulti = false
				break
			}
			for i := range methods[start:end] {
				infos[start+i].sig = first(ol[2*i])
				if h, ok := first(ol[2*i+1]).(string); ok {
					infos[start+i].help = h
				}
			}
		}
	}
	if !hasMulti {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for i, m := range methods {
			wg.Add(1)
			sem <- struct{}{}
			go func(i int, m string) {
				defer wg.Done()
				defer func() { <-sem }()
				if s, err := call(ctx, "system.methodSignature", []any{m}); err == nil {
					infos[i].sig = s
				}
				if h, err := call(ctx, "system.methodHelp", []any{m}); err == nil {
					infos[i].help, _ = h.(string)
				}
			}(i, m)
		}
		wg.Wait()
	}
	used := map[string]bool{}
	for i, m := range methods {
		t := toolFromSignature(slug, m, infos[i].sig, infos[i].help)
		for n := 2; used[t.Name]; n++ {
			t.Name = domain.SanitizeName(fmt.Sprintf("%s__%d", t.Name, n))
		}
		used[t.Name] = true
		res.Tools = append(res.Tools, t)
	}
	return res, nil
}

// first unwraps a multicall success entry ([value]); faults become nil.
func first(v any) any {
	if l, ok := v.([]any); ok && len(l) > 0 {
		return l[0]
	}
	return nil
}

func toList(v any) []any {
	l, _ := v.([]any)
	return l
}

// SchemaForType maps an XML-RPC type name to JSON Schema.
func SchemaForType(t string) map[string]any {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "int", "i4", "i8", "integer":
		return map[string]any{"type": "integer"}
	case "double", "float", "number":
		return map[string]any{"type": "number"}
	case "boolean", "bool":
		return map[string]any{"type": "boolean"}
	case "string", "str":
		return map[string]any{"type": "string"}
	case "datetime.iso8601", "datetime", "date":
		return map[string]any{"type": "string", "format": "date-time"}
	case "base64":
		return map[string]any{"type": "string", "contentEncoding": "base64"}
	case "array", "list":
		return map[string]any{"type": "array"}
	case "struct", "object", "dict":
		return map[string]any{"type": "object"}
	case "nil":
		return map[string]any{"type": "null"}
	}
	return map[string]any{}
}

func toolFromSignature(slug, method string, sig any, help string) *domain.Tool {
	t := baseTool(slug, method, help, "introspection")
	sigs, _ := sig.([]any)
	var alts [][]any // each: [ret, p1, p2...]
	for _, s := range sigs {
		if l, ok := s.([]any); ok && len(l) > 0 {
			alts = append(alts, l)
		}
	}
	if len(alts) == 0 {
		t.InputSchema = mustJSON(map[string]any{"type": "object",
			"properties": map[string]any{"args": map[string]any{"type": "array", "description": "Positional arguments (signature unknown)"}}})
		t.Binding.ParamOrder = []string{"args"}
		t.OutputSchema = wrapOut(map[string]any{})
		return t
	}
	maxN := 0
	for _, a := range alts {
		if len(a)-1 > maxN {
			maxN = len(a) - 1
		}
	}
	props := map[string]any{}
	for i := 0; i < maxN; i++ {
		name := fmt.Sprintf("arg%d", i)
		t.Binding.ParamOrder = append(t.Binding.ParamOrder, name)
		for _, a := range alts {
			if i+1 < len(a) {
				props[name], _ = SchemaForType(fmt.Sprint(a[i+1])), 0
				break
			}
		}
	}
	mkObj := func(a []any) map[string]any {
		var req []string
		for i := 0; i < len(a)-1; i++ {
			req = append(req, fmt.Sprintf("arg%d", i))
		}
		o := map[string]any{"type": "object", "properties": props}
		if len(req) > 0 {
			o["required"] = req
		}
		return o
	}
	in := mkObj(alts[0])
	if len(alts) > 1 {
		var one []any
		for _, a := range alts {
			var req []string
			for i := 0; i < len(a)-1; i++ {
				req = append(req, fmt.Sprintf("arg%d", i))
			}
			one = append(one, map[string]any{"required": req})
		}
		delete(in, "required")
		in["oneOf"] = one
	}
	t.InputSchema = mustJSON(in)
	t.OutputSchema = wrapOut(SchemaForType(fmt.Sprint(alts[0][0])))
	return t
}

func wrapOut(js map[string]any) json.RawMessage {
	if js["type"] == "object" {
		return mustJSON(js)
	}
	return mustJSON(map[string]any{"type": "object", "properties": map[string]any{"value": js}})
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func baseTool(slug, method, help, source string) *domain.Tool {
	desc := domain.SanitizeText(help, 500)
	if desc == "" {
		desc = "XML-RPC method " + method
	}
	t := &domain.Tool{
		Name: domain.ToolName(slug, method), ServiceSlug: slug, Title: method, Description: desc,
		Source: source, Enabled: true, Annotations: domain.GuessAnnotations(method),
		Binding: domain.Binding{MethodName: method},
	}
	return t
}

// ---------- manifest & docs ----------

// Manifest is the YAML fallback format.
type Manifest struct {
	Service  string              `yaml:"service"`
	Protocol string              `yaml:"protocol"`
	Endpoint string              `yaml:"endpoint"`
	Methods  []domain.MethodSpec `yaml:"methods"`
}

// ParseManifest parses a YAML manifest.
func ParseManifest(b []byte) (*Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if m.Protocol != "" && m.Protocol != "xmlrpc" {
		return nil, fmt.Errorf("manifest: only protocol xmlrpc is supported, got %q", m.Protocol)
	}
	if len(m.Methods) == 0 {
		return nil, fmt.Errorf("manifest: no methods")
	}
	return &m, nil
}

// ToolsFromSpecs builds tools from method specs. source is manifest|docs|llm.
func ToolsFromSpecs(slug string, specs []domain.MethodSpec, source string) []*domain.Tool {
	var out []*domain.Tool
	used := map[string]bool{}
	for _, s := range specs {
		if s.Name == "" {
			continue
		}
		t := baseTool(slug, s.Name, s.Description, source)
		props := map[string]any{}
		var req []string
		for i, p := range s.Params {
			name := p.Name
			if name == "" {
				name = fmt.Sprintf("arg%d", i)
			}
			props[name] = SchemaForType(p.Type)
			t.Binding.ParamOrder = append(t.Binding.ParamOrder, name)
			if p.Required == nil || *p.Required {
				req = append(req, name)
			}
		}
		in := map[string]any{"type": "object", "properties": props}
		if len(req) > 0 {
			in["required"] = req
		}
		t.InputSchema = mustJSON(in)
		t.OutputSchema = wrapOut(SchemaForType(s.Returns))
		for n := 2; used[t.Name]; n++ {
			t.Name = domain.SanitizeName(fmt.Sprintf("%s__%d", t.Name, n))
		}
		used[t.Name] = true
		out = append(out, t)
	}
	return out
}

var (
	tagRE    = regexp.MustCompile(`(?s)<[^>]*>`)
	methodRE = regexp.MustCompile(`([A-Za-z_][\w]*(?:\.[A-Za-z_][\w]*)+|[a-z][\w]*)\(([^)]*)\)\s*(?:(?:->|→|=>|returns?|:)\s*([A-Za-z0-9_.]+))?\s*(?:[-—–:]\s*(.*))?`)
	knownTy  = map[string]bool{"int": true, "i4": true, "i8": true, "integer": true, "double": true, "float": true, "boolean": true,
		"bool": true, "string": true, "str": true, "array": true, "struct": true, "base64": true, "datetime": true, "datetime.iso8601": true}
)

// ParseDocs is the deterministic documentation parser used when no LLM is
// configured. It understands lines such as
//
//	morgue.getDrawer(drawerId: int) → struct — fetch a drawer
func ParseDocs(text string) []domain.MethodSpec {
	text = strings.ReplaceAll(text, "&rarr;", "→")
	text = strings.ReplaceAll(text, "&gt;", ">")
	text = strings.ReplaceAll(text, "&mdash;", "—")
	text = strings.NewReplacer("</li>", "\n", "</p>", "\n", "</tr>", "\n", "<br>", "\n", "<br/>", "\n", "</code>", " ").Replace(text)
	text = tagRE.ReplaceAllString(text, "")
	var out []domain.MethodSpec
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		m := methodRE.FindStringSubmatch(line)
		if m == nil || !strings.Contains(m[1], ".") {
			continue
		}
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		spec := domain.MethodSpec{Name: m[1], Returns: m[3], Description: strings.TrimSpace(m[4])}
		for i, p := range strings.Split(m[2], ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			ps := domain.ParamSpec{Name: fmt.Sprintf("arg%d", i), Type: "string"}
			switch {
			case strings.Contains(p, ":"):
				kv := strings.SplitN(p, ":", 2)
				ps.Name, ps.Type = strings.TrimSpace(kv[0]), strings.TrimSpace(kv[1])
			case len(strings.Fields(p)) == 2:
				f := strings.Fields(p)
				if knownTy[strings.ToLower(f[0])] {
					ps.Type, ps.Name = f[0], f[1]
				} else {
					ps.Name, ps.Type = f[0], strings.Trim(f[1], "()")
				}
			default:
				ps.Name = p
			}
			spec.Params = append(spec.Params, ps)
		}
		out = append(out, spec)
	}
	return out
}
