#!/usr/bin/env bash
# End-to-end smoke test: starts the graveyard, then drives the gateway through
# its stdio MCP interface (register -> list -> call). Used by the
# "Raise the Dead" Kiro hook and `make e2e`.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN="$ROOT/bin"
[ -x "$BIN/necro" ] && [ -x "$BIN/graveyard" ] || { echo "run 'make build' first" >&2; exit 1; }

DATA="$(mktemp -t necro-e2e.XXXXXX.json)"; rm -f "$DATA"
"$BIN/graveyard" >/dev/null 2>&1 &
GY=$!
trap 'kill $GY 2>/dev/null || true; rm -f "$DATA"' EXIT
for _ in $(seq 1 30); do curl -fs "http://localhost:8001/CryptBank?wsdl" >/dev/null 2>&1 && break; sleep 0.2; done

export NECRO_ALLOW_PRIVATE=true NECRO_DATA="$DATA"
python3 - "$BIN/necro" <<'PY'
import json, subprocess, sys
p = subprocess.Popen([sys.argv[1], "mcp", "--stdio"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
nid = 0
def rpc(method, params=None):
    global nid
    nid += 1
    p.stdin.write(json.dumps({"jsonrpc": "2.0", "id": nid, "method": method, "params": params or {}}) + "\n"); p.stdin.flush()
    while True:
        m = json.loads(p.stdout.readline())
        if m.get("id") == nid:
            return m
def call(name, args):
    r = rpc("tools/call", {"name": name, "arguments": args})["result"]
    return r["isError"], r["content"][0]["text"], r.get("structuredContent")
rpc("initialize", {"protocolVersion": "2025-06-18"})
for url in ["http://localhost:8001/CryptBank", "http://localhost:8002/HauntedHotel", "http://localhost:8003/RPC2"]:
    err, text, _ = call("necro__register_service", {"url": url})
    assert not err, text
    print("registered:", text[:90])
names = [t["name"] for t in rpc("tools/list")["result"]["tools"]]
assert "crypt_bank__get_balance" in names and "haunted_hotel__search_rooms" in names, names
err, text, sc = call("crypt_bank__get_balance", {"accountId": "666"})
assert not err and sc["GetBalanceReturn"] == 1234.5, (text, sc)
err, text, sc = call("crypt_bank__get_balance", {"accountId": "000"})
assert err and "UnknownAccount" in text, text
err, text, sc = call("haunted_hotel__search_rooms", {"checkIn": "2026-10-31", "checkOut": "2026-11-01", "roomType": "Suite"})
assert not err and sc["rooms"][0]["number"] == "666", (text, sc)
print("E2E OK: balance=1234.5, fault surfaced as isError, hotel enum query works")
p.stdin.close(); p.wait(timeout=5)
PY
