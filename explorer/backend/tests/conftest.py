import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

# test_api.py runs against real Snowflake through the connection named in
# SNOWFLAKE_CONNECTION_NAME (for example snowstate_dev), and skips without one.
