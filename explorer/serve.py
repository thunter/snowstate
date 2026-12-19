"""Start Explorer on SAR: `python serve.py`, the app.yml run command.

SAR runs commands without a shell, so this does what a shell line would: put
the packages the build installed into .python_packages on the path, and
listen on every interface at the port SAR sets in PORT.
"""

from __future__ import annotations

import os
import sys
from collections.abc import Mapping
from pathlib import Path

ROOT = Path(__file__).resolve().parent


def add_packages(root: Path, path: list[str]) -> None:
    path[:0] = [str(root / ".python_packages"), str(root / "backend")]


def server_config(env: Mapping[str, str]) -> dict:
    # Every interface: SAR routes requests to the container, never from outside it.
    return {"host": "0.0.0.0", "port": int(env.get("PORT", "8080"))}


def main() -> None:
    add_packages(ROOT, sys.path)
    import uvicorn

    import main as explorer

    uvicorn.run(explorer.app, **server_config(os.environ))


if __name__ == "__main__":
    main()
