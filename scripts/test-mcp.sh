#!/usr/bin/env bash
set -euo pipefail

BASE_URL="${1:-https://mykid.mcp.fn.flaatten.org}"
AUTH_TOKEN="${MCP_AUTH_TOKEN:-}"
SSE_OUTPUT=$(mktemp)
SSE_PID=""
trap 'kill $SSE_PID 2>/dev/null; rm -f "$SSE_OUTPUT"' EXIT

AUTH_HEADER=()
if [[ -n "$AUTH_TOKEN" ]]; then
  AUTH_HEADER=(-H "Authorization: Bearer $AUTH_TOKEN")
fi

echo "=== mykid MCP Service Test ==="
echo "URL: $BASE_URL"
[[ -n "$AUTH_TOKEN" ]] && echo "Auth: enabled" || echo "Auth: disabled"
echo ""

# Health check
echo -n "Health check... "
HEALTH=$(curl -sf "$BASE_URL/health")
[[ "$HEALTH" == "ok" ]] && echo "OK" || { echo "FAILED: $HEALTH"; exit 1; }

# Connect SSE in background
curl -sN "${AUTH_HEADER[@]}" "$BASE_URL/sse" > "$SSE_OUTPUT" 2>&1 &
SSE_PID=$!
sleep 2

# Extract session ID
SESSION_ID=$(grep -o 'sessionId=[^ ]*' "$SSE_OUTPUT" | head -1 | cut -d= -f2 | tr -d '[:space:]')
[[ -z "$SESSION_ID" ]] && { echo "Failed to get session ID"; cat "$SSE_OUTPUT"; exit 1; }
echo "Session: $SESSION_ID"
echo ""

LINES_SEEN=0

post() {
  curl -sf -X POST "$BASE_URL/message?sessionId=$SESSION_ID" \
    "${AUTH_HEADER[@]}" \
    -H "Content-Type: application/json" -d "$1" || true
}

read_response() {
  sleep 3
  local all_data
  all_data=$(grep '^data: ' "$SSE_OUTPUT" | tail -n +$((LINES_SEEN + 1)))
  LINES_SEEN=$(grep -c '^data: ' "$SSE_OUTPUT" || true)
  local last
  last=$(echo "$all_data" | tail -1 | sed 's/^data: //')
  echo "$last" | python3 -m json.tool 2>/dev/null || echo "$last"
}

# Initialize
echo "--- Initialize ---"
post '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}'
read_response

# List tools
echo ""
echo "--- Tools ---"
post '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
read_response

# Week plan
echo ""
echo "--- Week Plan (current) ---"
post '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_week_plan","arguments":{}}}'
read_response

# Kindergarten info
echo ""
echo "--- Kindergarten Info ---"
post '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_kindergarten_info","arguments":{}}}'
read_response

# Newsletters
echo ""
echo "--- Newsletters ---"
post '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_newsletters","arguments":{}}}'
read_response

echo ""
echo "=== Done ==="
