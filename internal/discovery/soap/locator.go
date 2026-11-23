package soap

import (
	"context"
	"fmt"
	"strings"

	"necro-gateway/internal/xmlx"
)

// GetFunc performs a GET returning body and HTTP status.
type GetFunc func(ctx context.Context, url string) ([]byte, int, error)

// Located is the outcome of WSDL location.
type Located struct {
	URL  string
	Body []byte
}

// IsWSDL reports whether body is an XML document rooted at definitions/description.
func IsWSDL(body []byte) bool {
	n, err := xmlx.ParseBytes(body)
	if err != nil {
		return false
	}
	return n.Local == "definitions" || n.Local == "description"
}

// Locate finds the WSDL for a registered URL, probing in the documented order.
// Every attempt is reported through logf.
func Locate(ctx context.Context, get GetFunc, u string, logf func(level, f string, a ...any)) (*Located, error) {
	if logf == nil {
		logf = func(string, string, ...any) {}
	}
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	base := u
	if i := strings.IndexByte(u, '?'); i >= 0 {
		base = u[:i]
	}
	cands := []string{u, u + sep + "wsdl", u + sep + "WSDL", u + sep + "singleWsdl", base + ".wsdl"}
	var attempts []string
	try := func(c string) *Located {
		body, status, err := get(ctx, c)
		switch {
		case err != nil:
			logf("warn", "probe %s → %v", c, err)
			attempts = append(attempts, fmt.Sprintf("%s: %v", c, err))
		case status >= 400:
			logf("warn", "probe %s → HTTP %d", c, status)
			attempts = append(attempts, fmt.Sprintf("%s: HTTP %d", c, status))
		case !IsWSDL(body):
			logf("warn", "probe %s → HTTP %d but not a WSDL", c, status)
			attempts = append(attempts, fmt.Sprintf("%s: not a WSDL", c))
		default:
			logf("info", "found WSDL at %s", c)
			return &Located{URL: c, Body: body}
		}
		return nil
	}
	seen := map[string]bool{}
	for _, c := range cands {
		if seen[c] {
			continue
		}
		seen[c] = true
		if l := try(c); l != nil {
			return l, nil
		}
	}
	// ?disco
	dc := u + sep + "disco"
	if body, status, err := get(ctx, dc); err == nil && status < 400 {
		if n, err := xmlx.ParseBytes(body); err == nil {
			var find func(*xmlx.Node) string
			find = func(x *xmlx.Node) string {
				if x.Local == "contractRef" && x.Attr("ref") != "" {
					return x.Attr("ref")
				}
				for _, c := range x.Children {
					if r := find(c); r != "" {
						return r
					}
				}
				return ""
			}
			if ref := find(n); ref != "" {
				if abs, err := resolveURL(dc, ref); err == nil {
					logf("info", "disco points at %s", abs)
					if l := try(abs); l != nil {
						return l, nil
					}
				}
			}
		}
	} else {
		attempts = append(attempts, dc+": unavailable")
	}
	return nil, fmt.Errorf("no WSDL found; tried: %s", strings.Join(attempts, "; "))
}
