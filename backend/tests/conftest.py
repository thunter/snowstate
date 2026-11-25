import os
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

# Integration tests run against real Snowflake through a named connection.
os.environ.setdefault("SNOWFLAKE_CONNECTION_NAME", "snowstate_dev")
