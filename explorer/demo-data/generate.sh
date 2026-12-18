#!/usr/bin/env bash
# Generate Explorer's demo backend, in the database and schema set in
# snowstate.yaml, which must be marked demo or dev. Requires terraform, the snow
# CLI with the snowstate_dev connection, SNOWSTATE_SNOWFLAKE__* for the account,
# user and key, and the repo's built bin/snowstate (override with
# SNOWSTATE_BIN). Set VERBOSE=1 to see terraform output.
set -euo pipefail
cd "$(dirname "$0")"
exec python3 -u story.py "$@"
