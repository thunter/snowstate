"""How SAR starts Explorer (SPEC §14.4): no shell, so serve.py does what a
shell line used to: find the packages the build installed and use SAR's port."""

import sys
from pathlib import Path

import yaml

EXPLORER = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(EXPLORER))

import serve


def test_it_listens_on_the_port_sar_gives_it_on_every_interface():
    assert serve.server_config({"PORT": "9000"}) == {"host": "0.0.0.0", "port": 9000}


def test_it_defaults_to_port_8080():
    assert serve.server_config({})["port"] == 8080


def test_it_finds_the_packages_the_build_installed(tmp_path):
    path = ["x"]
    serve.add_packages(tmp_path, path)
    assert path == [str(tmp_path / ".python_packages"), str(tmp_path / "backend"), "x"]


def test_every_command_in_the_manifest_is_an_argument_list():
    app = yaml.safe_load((EXPLORER / "app.yml").read_text())
    commands = [*app["install"]["commands"], *app["build"]["commands"], app["run"]["command"]]
    assert all(isinstance(c, list) and all(isinstance(a, str) for a in c) for c in commands)
    assert app["run"]["command"] == ["python", "serve.py"]
