# Necromancer (Kiro Crew bot)
`crew.json` wires the Necro-Gateway MCP server into a Crew agent. `guard.sh` is the `PreToolUse` hook: it exits `2` (deny) for state-changing tools unless the user holds the `high-priest` role.

Try it locally without Crew:
```bash
echo '{"tool_name":"crypt_bank__transfer","user":{"roles":["member"]}}' | crew/guard.sh; echo "exit=$?"   # 2
echo '{"tool_name":"crypt_bank__transfer","user":{"roles":["high-priest"]}}' | crew/guard.sh; echo "exit=$?" # 0
echo '{"tool_name":"crypt_bank__get_balance","user":{"roles":[]}}' | crew/guard.sh; echo "exit=$?"          # 0
```
> The exact Crew config schema was written from the architecture doc and has **not** been validated against a live Crew workspace; adjust field names if Crew rejects it. The guard logic itself is tested above.
