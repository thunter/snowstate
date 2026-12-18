"""The demo generator backdates versions by writing snowstate's tables directly,
so it must only ever target a database marked as demo or dev."""

import sys
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import story


@pytest.mark.parametrize("database", ["TF_STATE_DEV", "DEMO", "SNOWSTATE_DEMO", "dev_tf_state", "TF-STATE-DEV"])
def test_a_database_marked_demo_or_dev_is_allowed(database):
    story.check_target(database)


@pytest.mark.parametrize("database", ["TF_STATE", "TF_STATE_PROD", "DEVICES", "TF_STATE_DEVOPS", "DEMOGRAPHICS", ""])
def test_any_other_database_is_refused(database):
    with pytest.raises(SystemExit, match="demo or dev"):
        story.check_target(database)


def test_the_target_comes_from_the_snowstate_config(tmp_path):
    cfg = tmp_path / "snowstate.yaml"
    cfg.write_text("snowflake:\n  role: R\n  database: TF_STATE_DEV\n  schema: DEMO_BACKEND\n  auth: keypair\n")
    assert story.target(cfg) == ("TF_STATE_DEV", "DEMO_BACKEND")


def test_the_shipped_config_targets_a_dev_database():
    database, _ = story.target(story.CONFIG)
    story.check_target(database)


def test_the_environment_overrides_the_config_as_it_does_for_snowstate(tmp_path):
    cfg = tmp_path / "snowstate.yaml"
    cfg.write_text("snowflake:\n  database: TF_STATE_DEV\n  schema: DEMO_BACKEND\n")
    env = {"SNOWSTATE_SNOWFLAKE__DATABASE": "TF_STATE_PROD", "SNOWSTATE_SNOWFLAKE__SCHEMA": "BACKEND"}
    assert story.target(cfg, env) == ("TF_STATE_PROD", "BACKEND")


def test_only_the_snowflake_section_names_the_target(tmp_path):
    cfg = tmp_path / "snowstate.yaml"
    cfg.write_text("snowflake:\n  database: TF_STATE_DEV\n  schema: DEMO_BACKEND\nother:\n  database: TF_STATE_PROD\n")
    assert story.target(cfg, {}) == ("TF_STATE_DEV", "DEMO_BACKEND")
