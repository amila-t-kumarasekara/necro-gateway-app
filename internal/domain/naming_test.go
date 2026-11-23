package domain

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestSnake(t *testing.T) {
	cases := map[string]string{
		"GetBalance":        "get_balance",
		"getHTTPResponse":   "get_http_response",
		"inv.listPlots":     "inv_list_plots",
		"Transfer":          "transfer",
		"ListTransactions2": "list_transactions2",
		"already_snake":     "already_snake",
	}
	for in, want := range cases {
		if got := Snake(in); got != want {
			t.Errorf("Snake(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestToolNameLimits(t *testing.T) {
	n := ToolName("svc", strings.Repeat("VeryLongOperationName", 10))
	if len(n) > MaxToolName || !ToolNameRE.MatchString(n) {
		t.Fatalf("bad tool name %q (%d)", n, len(n))
	}
}

func TestGuessAnnotations(t *testing.T) {
	if !GuessAnnotations("GetBalance").ReadOnlyHint {
		t.Error("GetBalance should be read-only")
	}
	if !GuessAnnotations("inv.listPlots").ReadOnlyHint {
		t.Error("inv.listPlots should be read-only")
	}
	if !GuessAnnotations("CancelBooking").DestructiveHint {
		t.Error("CancelBooking should be destructive")
	}
	a := GuessAnnotations("Transfer")
	if a.ReadOnlyHint || a.DestructiveHint {
		t.Error("Transfer should be neither (explicit override needed)")
	}
}

// P9: the sanitizer is idempotent and always yields a valid tool name.
func TestPropSanitizeIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.String().Draw(t, "s")
		once := SanitizeName(s)
		if twice := SanitizeName(once); twice != once {
			t.Fatalf("not idempotent: %q -> %q -> %q", s, once, twice)
		}
		if !ToolNameRE.MatchString(once) {
			t.Fatalf("invalid name %q from %q", once, s)
		}
	})
}

func TestPropToolNameValid(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		slug := rapid.StringMatching(`[a-z][a-z0-9_]{0,30}`).Draw(t, "slug")
		op := rapid.String().Draw(t, "op")
		if n := ToolName(slug, op); !ToolNameRE.MatchString(n) {
			t.Fatalf("invalid %q", n)
		}
	})
}
