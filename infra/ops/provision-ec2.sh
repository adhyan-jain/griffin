#!/usr/bin/env bash
# infra/ops/provision-ec2.sh
# Delegating wrapper for infra/provision-ec2.sh (RFC Phase 0 compatibility)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
exec "${HERE}/infra/provision-ec2.sh" "$@"
