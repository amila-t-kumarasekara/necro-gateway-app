package domain

import (
	"crypto/sha1"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
)

// ToolNameRE is the pattern every tool name must match.
var ToolNameRE = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// MaxToolName is the maximum tool name length.
const MaxToolName = 64

// Snake converts CamelCase / dotted identifiers to snake_case.
func Snake(s string) string {
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		switch {
		case unicode.IsUpper(r):
			if i > 0 {
				prev := rs[i-1]
				nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
					b.WriteByte('_')
				}
			}
			b.WriteRune(unicode.ToLower(r))
		case unicode.IsLetter(r) && r < 128, unicode.IsDigit(r) && r < 128:
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	for strings.Contains(out, "__") {
		out = strings.ReplaceAll(out, "__", "_")
	}
	return strings.Trim(out, "_")
}

// SanitizeName forces s to match ToolNameRE. It is idempotent.
func SanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "_"
	}
	if len(out) > MaxToolName {
		h := sha1.Sum([]byte(out))
		out = out[:MaxToolName-7] + "_" + hex.EncodeToString(h[:])[:6]
	}
	return out
}

// Slugify makes a service slug (snake case, [a-z0-9_]).
func Slugify(s string) string {
	s = strings.ToLower(Snake(s))
	if s == "" {
		s = "service"
	}
	if len(s) > 32 {
		s = s[:32]
	}
	return strings.Trim(s, "_")
}

// ToolName builds "{slug}__{snake(op)}".
func ToolName(slug, op string) string {
	return SanitizeName(slug + "__" + Snake(op))
}

var readPrefixes = []string{"get", "list", "find", "search", "query", "lookup", "describe", "read", "check", "is", "has"}
var destructivePrefixes = []string{"delete", "remove", "cancel", "purge", "drop", "destroy"}

// GuessAnnotations applies the read-only / destructive name heuristic.
func GuessAnnotations(op string) ToolAnnotations {
	words := strings.Split(Snake(op), "_")
	first := ""
	if len(words) > 0 {
		first = words[0]
	}
	// XML-RPC style "ns.method": use the last dotted segment.
	if i := strings.LastIndex(op, "."); i >= 0 {
		w := strings.Split(Snake(op[i+1:]), "_")
		if len(w) > 0 {
			first = w[0]
		}
	}
	var a ToolAnnotations
	for _, p := range readPrefixes {
		if first == p {
			a.ReadOnlyHint = true
			a.IdempotentHint = true
		}
	}
	for _, p := range destructivePrefixes {
		if first == p {
			a.DestructiveHint = true
		}
	}
	return a
}

// SanitizeText strips control characters and caps length. Used for untrusted
// documentation strings.
func SanitizeText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = s[:max]
	}
	return s
}
