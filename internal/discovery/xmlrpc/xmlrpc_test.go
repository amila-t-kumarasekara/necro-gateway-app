package xmlrpc

import (
	"testing"
)

func TestParseDocs(t *testing.T) {
	html := `<html><body><h1>API</h1><ul>
<li><code>morgue.listDrawers()</code> → array — List all drawers.</li>
<li><code>morgue.getDrawer(drawerId: int)</code> → struct — Fetch one drawer.</li>
<li><code>morgue.checkIn(string name, int drawerId)</code> → struct</li></ul></body></html>`
	specs := ParseDocs(html)
	if len(specs) != 3 {
		t.Fatalf("want 3 methods, got %d: %+v", len(specs), specs)
	}
	if specs[1].Name != "morgue.getDrawer" || specs[1].Params[0].Name != "drawerId" || specs[1].Params[0].Type != "int" || specs[1].Returns != "struct" {
		t.Errorf("bad parse: %+v", specs[1])
	}
	if specs[2].Params[0].Name != "name" || specs[2].Params[0].Type != "string" {
		t.Errorf("type-first params: %+v", specs[2].Params)
	}
	tools := ToolsFromSpecs("m", specs, "docs")
	if tools[1].Name != "m__morgue_get_drawer" || tools[1].Source != "docs" {
		t.Errorf("tool: %+v", tools[1])
	}
}

func TestManifest(t *testing.T) {
	m, err := ParseManifest([]byte(`
service: graveyard_inventory
protocol: xmlrpc
endpoint: http://localhost:8003/RPC2
methods:
  - name: inv.getItem
    description: Fetch a tombstone by ID
    params: [{ name: itemId, type: int }]
`))
	if err != nil {
		t.Fatal(err)
	}
	tools := ToolsFromSpecs(m.Service, m.Methods, "manifest")
	if len(tools) != 1 || tools[0].Name != "graveyard_inventory__inv_get_item" || !tools[0].Annotations.ReadOnlyHint {
		t.Fatalf("%+v", tools[0])
	}
	if _, err := ParseManifest([]byte("protocol: soap\nmethods: [{name: a}]")); err == nil {
		t.Error("non-xmlrpc manifest must be rejected")
	}
}
