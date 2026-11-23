#!/usr/bin/env bash
# PreToolUse guard for the "Necromancer" Crew bot.
# Reads the hook event JSON on stdin; exits 2 (deny) for state-changing legacy
# tools unless the requesting user has the #high-priest role.
# Matcher (crew/crew.json): *__transfer|*__book_*|*__cancel_*|*__delete_*
set -euo pipefail
EVENT="$(cat)"
TOOL="$(printf '%s' "$EVENT" | python3 -c 'import sys,json; e=json.load(sys.stdin); print(e.get("tool_name") or e.get("toolName") or "")' 2>/dev/null || true)"
ROLES="${CREW_USER_ROLES:-$(printf '%s' "$EVENT" | python3 -c 'import sys,json; e=json.load(sys.stdin); print(",".join(e.get("user",{}).get("roles",[])))' 2>/dev/null || true)}"
case "$TOOL" in
  *__transfer|*__book_*|*__cancel_*|*__delete_*|*__reserve_*|*__check_in)
    if [[ ",$ROLES," != *",high-priest,"* ]]; then
      echo "🪦 Denied: $TOOL changes legacy state; ask a #high-priest." >&2
      exit 2
    fi ;;
esac
exit 0
