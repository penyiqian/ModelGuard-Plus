import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch


script = Path(__file__).resolve().parents[1] / "scripts" / "publish-release.py"
spec = importlib.util.spec_from_file_location("publish_release", script)
publisher = importlib.util.module_from_spec(spec)
spec.loader.exec_module(publisher)


class ReleaseVisibilityTest(unittest.TestCase):
    def test_delayed_draft_and_upload_are_written_once(self):
        tag = "v" + (publisher.ROOT / "VERSION").read_text().strip()
        draft = {"tag_name": tag, "draft": True}
        complete = dict(draft, assets=[{"name": "package", "state": "uploaded", "digest": "sha256:" + "a" * 64}])
        snapshots = [None, None, draft, draft, complete]
        assets = {"package": (Path("package"), "a" * 64)}
        with (
            patch.object(publisher, "get_release", side_effect=snapshots),
            patch.object(publisher, "release_assets", return_value=assets),
            patch.object(publisher.time, "sleep"),
            patch.object(publisher, "run", return_value="org/repo") as run,
        ):
            publisher.publish(tag)
        writes = [call.args[2] for call in run.call_args_list if call.args[:2] == ("gh", "release")]
        self.assertEqual(writes, ["create", "upload", "edit"])

    def test_missing_release_times_out(self):
        with (
            patch.object(publisher, "get_release", return_value=None),
            patch.object(publisher.time, "sleep"),
            self.assertRaisesRegex(ValueError, "Timed out"),
        ):
            publisher.wait_for_release("org/repo", "v1")
