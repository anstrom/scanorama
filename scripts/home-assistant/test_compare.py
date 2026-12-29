from contextlib import redirect_stderr, redirect_stdout
from io import StringIO
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

from compare import assignment, main, missing


class CompareTest(unittest.TestCase):
    def test_missing(self):
        sources = {
            "dhcp": """DHCP: list = [
                {"domain":"lamp", "hostname":"lamp-*", "macaddress":"020000*"},
                {"domain":"lamp", "hostname":"lamp-*"},
                {"domain":"switch", "hostname":"hub*"},
                {"domain":"ignored", "registered_devices":True},
                {"domain":"adapter", "macaddress":"020001*"}]""",
            "zeroconf": """HOMEKIT = {}
ZEROCONF = {"_Lamp._tcp.local.": [{"domain":"lamp"}], "_hint._tcp.local.": [{"domain":"hint"}],
            "_Hub._udp.local.": [{"domain":"shared", "name":"hub*"}, {"domain":"other"}]}""",
            "ssdp": 'SSDP = {"hub": [{"manufacturer":"Example", "st":"urn:example"}]}',
        }
        catalog = {"mdns": {"_lamp._tcp": {}}, "mdns_hints": {"_hint._tcp": {"iot": 15}},
                   "hostname": [{"pattern": "^lamp-"}]}
        self.assertEqual(missing(sources, catalog), {
            "mdns": {"_hub._udp": [{"domain":"shared", "name":"hub*"}, {"domain":"other"}]},
            "hostname_mac": [{"domain":"lamp", "hostname":"lamp-*", "macaddress":"020000*"}],
            "hostname_mac_overlap": [],
            "hostname_suggestions": [{"domain":"switch", "hostname":"hub*"}],
            "ssdp": {"hub": [{"manufacturer":"Example", "st":"urn:example"}]},
        })

    def test_paired_names(self):
        exact = {"domain": "lab", "hostname": "lab-one", "macaddress": "02005E0*"}
        broad = {"domain": "lab", "hostname": "lab-*", "macaddress": "02005E*"}
        other = dict(exact, macaddress="02005E1*")
        sources = {"zeroconf": "ZEROCONF = {}", "ssdp": "SSDP = {}",
                   "dhcp": f"DHCP = {[exact, broad, other]}"}
        hints = [{"name": "lab-one", "mac_prefixes": ["02005e0"]},
                 {"pattern": "^lab-[0-9]+$", "mac_prefixes": ["02005e"]}]
        result = missing(sources, {"hostname": []}, hints)
        self.assertEqual(result["hostname_mac"], [other])
        self.assertEqual(result["hostname_mac_overlap"], [broad])

    def test_no_execution(self):
        self.assertEqual(assignment("raise RuntimeError()\nDHCP = []", "DHCP"), [])
        for source in ("DHCP = list()", "OTHER = []", "DHCP = []\nDHCP = []"):
            with self.assertRaises(ValueError):
                assignment(source, "DHCP")

    def test_local_directory(self):
        with TemporaryDirectory() as tmp:
            directory = Path(tmp)
            (directory / "dhcp.py").write_text("DHCP = []", encoding="utf-8")
            (directory / "zeroconf.py").write_text("ZEROCONF = {}", encoding="utf-8")
            errors = StringIO()
            with redirect_stderr(errors), self.assertRaises(SystemExit) as exit_status:
                main([tmp])
            self.assertEqual(exit_status.exception.code, 2)
            self.assertIn(str(directory / "ssdp.py"), errors.getvalue())
            self.assertNotIn("Traceback", errors.getvalue())

            (directory / "ssdp.py").write_text(
                'SSDP = {"lamp": [{"st": "urn:example"}]}', encoding="utf-8")
            output = StringIO()
            with redirect_stdout(output):
                main([tmp])
            self.assertEqual(json.loads(output.getvalue())["ssdp"], {"lamp": [{"st": "urn:example"}]})
