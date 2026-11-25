#!/usr/bin/env bash
# Generate the Snowstate Explorer demo backend (TF_STATE_DEV.DEMO_BACKEND).
# Requires: sql/00_accountadmin_setup.sql has been run, terraform, the snow CLI
# with the snowstate_dev connection, and a built snowstate binary
# (override with SNOWSTATE_BIN). Set VERBOSE=1 to see terraform output.
set -euo pipefail
cd "$(dirname "$0")"
exec python3 -u story.py "$@"
