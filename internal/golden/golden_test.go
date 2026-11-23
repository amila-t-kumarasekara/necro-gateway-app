// Package golden snapshot-tests WSDL → tool JSON for every fixture in
// testdata/wsdl. Run `make golden` to refresh the snapshots.
package golden

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"necro-gateway/internal/discovery/soap"
)

func TestGoldenWSDL(t *testing.T) {
	files, _ := filepath.Glob("../../testdata/wsdl/*.wsdl")
	if len(files) == 0 {
		t.Fatal("no fixtures found")
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".wsdl")
		t.Run(name, func(t *testing.T) {
			abs, _ := filepath.Abs(f)
			fetch := func(_ context.Context, u string) ([]byte, error) {
				return os.ReadFile(strings.TrimPrefix(u, "file://"))
			}
			r := soap.NewResolver(fetch)
			if err := r.LoadWSDL(context.Background(), "file://"+abs); err != nil {
				t.Fatal(err)
			}
			d, err := soap.Describe(r, strings.ReplaceAll(name, "-", "_"), "http://example.invalid/ep")
			if err != nil {
				t.Fatal(err)
			}
			got, _ := json.MarshalIndent(map[string]any{"endpoint": d.Endpoint, "tools": d.Tools}, "", "  ")
			got = append(got, '\n')
			gp := filepath.Join("../../testdata/golden", name+".json")
			if os.Getenv("UPDATE_GOLDEN") != "" {
				if err := os.WriteFile(gp, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(gp)
			if err != nil {
				t.Fatalf("missing golden %s (run `make golden`): %v", gp, err)
			}
			if string(want) != string(got) {
				t.Fatalf("golden mismatch for %s; run `make golden` and review the diff.\n%s", name, firstDiff(string(want), string(got)))
			}
		})
	}
}

func firstDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(al) && i < len(bl); i++ {
		if al[i] != bl[i] {
			return fmt.Sprintf("line %d:\n- %s\n+ %s", i+1, al[i], bl[i])
		}
	}
	return "length differs"
}
