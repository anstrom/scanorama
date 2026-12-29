"""Keep the adapted data's source and license with every distribution."""
from pathlib import Path
import unittest

import yaml

from compare import COMMIT

ROOT = Path(__file__).resolve().parents[2]
NOTICE = "internal/productrules/LICENSE.home-assistant"


class ReleaseTest(unittest.TestCase):
    def test_notice(self):
        text = (ROOT / NOTICE).read_text()
        for source in ("zeroconf.py", "dhcp.py"):
            self.assertIn(f"/blob/{COMMIT}/homeassistant/generated/{source}", text)
        self.assertIn("Home Assistant", text)
        self.assertIn("Apache License", text)
        self.assertIn("END OF TERMS AND CONDITIONS", text)

    def test_distributions(self):
        config = yaml.safe_load((ROOT / ".goreleaser.yml").read_text())
        for archive in config["archives"]:
            self.assertIn({"src": NOTICE, "dst": "LICENSE.home-assistant"}, archive["files"])
        for package in config["nfpms"]:
            for fmt, directory in (("deb", "doc"), ("rpm", "licenses")):
                self.assertIn({
                    "src": NOTICE, "packager": fmt,
                    "dst": f"/usr/share/{directory}/scanorama/LICENSE.home-assistant",
                }, package["contents"])
        for image in config["dockers"]:
            self.assertIn(NOTICE, image["extra_files"])
            dockerfile = (ROOT / image["dockerfile"]).read_text()
            self.assertIn(f"COPY {NOTICE} /usr/share/licenses/scanorama/LICENSE.home-assistant", dockerfile)
