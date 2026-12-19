"""Run Explorer on your own computer: `uv run local.py --account ORG-ACCOUNT --user YOU`.

You sign in through your browser (Snowflake's own login page, or your SSO with
--sso), and Explorer reads with your
own role, so it shows the snowstate backends that role can see. It listens on
127.0.0.1 only: this is the one standalone mode, and to share Explorer you
deploy it on SAR instead (SPEC §14.4).
"""

from __future__ import annotations

import argparse
import os
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent
BACKEND = ROOT / "backend"
FRONTEND = ROOT / "frontend"
HOST = "127.0.0.1"
# The names a browser may use for it. Anything else is refused, so another
# site can't point its own name at 127.0.0.1 and read through your sign-in.
ALLOWED_HOSTS = ["127.0.0.1", "localhost"]

sys.path.insert(0, str(BACKEND))
from snowflake_access import LOCAL_ENV, pool


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(prog="uv run local.py", description=__doc__.split("\n\n")[0])
    p.add_argument("--account", required=True, help="Snowflake account identifier, such as ORG-ACCOUNT")
    p.add_argument("--user", help="your Snowflake user name (the browser sign-in asks if left out)")
    p.add_argument("--role", help="role to use; defaults to your default role")
    p.add_argument("--warehouse", help="warehouse to use; defaults to your default warehouse")
    p.add_argument("--sso", action="store_true", help="sign in through your account's SSO identity provider instead")
    p.add_argument("--port", type=int, default=8080, help="port on 127.0.0.1 (default 8080)")
    return p.parse_args(argv)


def server_config(args: argparse.Namespace) -> dict:
    return {"host": HOST, "port": args.port}


def connection_env(args: argparse.Namespace) -> dict[str, str]:
    """What the server reads to sign you in (see snowflake_access.local_params)."""
    return {name: str(v) if v is not True else "1" for key, name in LOCAL_ENV.items() if (v := getattr(args, key))}


def apply_env(args: argparse.Namespace, environ) -> None:
    """Set this run's sign-in, clearing any left in the shell from another run."""
    for name in LOCAL_ENV.values():
        environ.pop(name, None)
    environ.update(connection_env(args))
    # One connection: each one would need its own browser sign-in.
    pool.resize(1)


def guard(app):
    from starlette.middleware.trustedhost import TrustedHostMiddleware

    return TrustedHostMiddleware(app, allowed_hosts=ALLOWED_HOSTS)


def ui_is_current() -> bool:
    built = FRONTEND / "dist" / "index.html"
    if not built.is_file():
        return False
    sources = [FRONTEND / "index.html", FRONTEND / "package-lock.json", *(FRONTEND / "src").rglob("*")]
    return all(p.stat().st_mtime <= built.stat().st_mtime for p in sources if p.is_file())


def build_ui() -> None:
    """Build the UI if it is missing or older than its sources. That needs Node.js and npm."""
    if ui_is_current():
        return
    if not shutil.which("npm"):
        sys.exit("The UI isn't built and npm isn't installed. Install Node.js 22 or later, then run this again.")
    print("Building the UI ...", flush=True)
    subprocess.run(["npm", "ci", "--no-audit", "--no-fund"], cwd=FRONTEND, check=True)
    subprocess.run(["npm", "run", "build"], cwd=FRONTEND, check=True)


def main(argv: list[str] | None = None) -> None:
    args = parse_args(argv)
    build_ui()
    apply_env(args, os.environ)
    import uvicorn

    import main as explorer

    cfg = server_config(args)
    print(f"Explorer: http://{cfg['host']}:{cfg['port']}  (your browser opens to sign in on the first request)")
    uvicorn.run(guard(explorer.app), **cfg)


if __name__ == "__main__":
    main()
