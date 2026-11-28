#!/usr/bin/env bash
# scripts/host/install-brain.sh
# Sets up Antigravity (agy) as JJ's brain on the host:
# 1. Compiles cmd/griffin-mcp into ~/.griffin-host/griffin-mcp
# 2. Ensures token file exists (~/.griffin-host/token)
# 3. Registers the 'griffin' MCP server with agy
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TARGET_DIR="${HOME}/.griffin-host"
MCP_BIN="${TARGET_DIR}/griffin-mcp"
TOKEN_FILE="${GRIFFIN_HOST_TOKEN_FILE:-${TARGET_DIR}/token}"
API_URL="${GRIFFIN_API_URL:-http://localhost:8080}"

echo "=== Griffin Brain Setup for Antigravity (agy) ==="
mkdir -p "${TARGET_DIR}"

# 1. Build griffin-mcp
echo "[1/3] Building griffin-mcp..."
(cd "${REPO_ROOT}" && go build -o "${MCP_BIN}" ./cmd/griffin-mcp)
chmod 755 "${MCP_BIN}"
echo "Installed griffin-mcp to ${MCP_BIN}"

# 2. Check token file
echo "[2/3] Checking host token..."
if [ ! -f "${TOKEN_FILE}" ]; then
  if [ -n "${GRIFFIN_HOST_TOKEN:-}" ]; then
    echo "${GRIFFIN_HOST_TOKEN}" > "${TOKEN_FILE}"
    chmod 600 "${TOKEN_FILE}"
    echo "Created ${TOKEN_FILE} from GRIFFIN_HOST_TOKEN."
  else
    echo "WARNING: ${TOKEN_FILE} not found. Create it with your host token before running brain turns." >&2
  fi
else
  echo "Found host token at ${TOKEN_FILE}."
fi

# 3. Register MCP server with agy
echo "[3/3] Registering MCP server with agy..."
if ! command -v agy >/dev/null 2>&1; then
  echo "WARNING: agy binary not found on PATH. Install it and rerun this script." >&2
  exit 0
fi

# Remove existing registration if present, then add
agy mcp remove griffin 2>/dev/null || true
agy mcp add -e "GRIFFIN_API_URL=${API_URL}" -e "GRIFFIN_HOST_TOKEN_FILE=${TOKEN_FILE}" griffin -- "${MCP_BIN}"
echo "MCP server 'griffin' registered successfully."
agy mcp list
echo "=== Setup complete ==="
