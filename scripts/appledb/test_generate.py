import contextlib
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import generate
import upstream

COMMIT = "a" * 40
LICENSE = b"MIT License\n"


def make_archive(entries):
    stream = io.BytesIO()
    root = "appledb-" + COMMIT
    with tarfile.open(fileobj=stream, mode="w:gz", format=tarfile.PAX_FORMAT,
                      pax_headers={"comment": COMMIT}) as archive:
        directory = tarfile.TarInfo(root)
        directory.type = tarfile.DIRTYPE
        directory.mtime = 1767225600  # 2026-01-01 UTC
        archive.addfile(directory)
        files = {"LICENSE": LICENSE, **{
            f"deviceFiles/{name}.json": json.dumps(row).encode() for name, row in entries.items()
        }}
        for path, data in files.items():
            entry = tarfile.TarInfo(f"{root}/{path}")
            entry.size = len(data)
            archive.addfile(entry, io.BytesIO(data))
    return stream.getvalue()


class SourceTests(unittest.TestCase):
    @patch.object(upstream, "MIN_CODES", 1)
    def test_reads_identifiers_groups_variants_and_excludes_other_devices(self):
        homepod = {"type": "HomePod", "name": "HomePod mini", "released": "2020-11-16"}
        mac = {"type": "MacBook Air", "name": "MacBook Air (M2, 2022)", "released": "2022-07-15"}
        data = make_archive({
            "HomePod/AudioAccessory5,1-CHN": {
                **homepod, "identifier": "AudioAccessory5,1", "name": "HomePod mini (China Mainland)"
            },
            "HomePod/AudioAccessory5,1-wifi": {
                **homepod, "identifier": ["AudioAccessory5,1", "AudioAccessorySingle5,1"]
            },
            "MacBook Air/different-filename": {**mac, "identifier": "Mac14,2"},
            "MacBook Air/future": {**mac, "identifier": "Mac42,3", "released": "2027-01-01"},
            "MacBook Air/internal": {**mac, "identifier": "Mac42,4", "internal": True},
            "MacBook Air/prototype": {**mac, "identifier": "Mac42,5", "name": "Prototype MacBook Air"},
            "MacBook Air/unreleased": {**mac, "identifier": "Mac42,6", "released": None},
            "Mac mini/adp": {**mac, "type": "Mac mini", "name": "Developer Transition Kit", "identifier": "ADP3,2"},
            "Batteries/part": {**mac, "type": "Batteries", "identifier": "Mac42,7"},
            "Simulator/model": {**mac, "type": "Simulator", "identifier": "Mac42,8"},
            "VirtualMac/model": {**mac, "type": "Virtual Machine", "identifier": "VirtualMac2,1"},
        })
        codes = upstream.snapshot(COMMIT, io.BytesIO(data), LICENSE)["codes"]
        self.assertEqual(set(codes), {"AudioAccessory5,1", "AudioAccessorySingle5,1", "Mac14,2"})
        self.assertEqual(len(codes["AudioAccessory5,1"]), 2)
        self.assertEqual(generate.model_names(codes, {})["AudioAccessory5,1"], "HomePod mini")
        with self.assertRaises(EOFError):
            upstream.snapshot(COMMIT, io.BytesIO(data[:-8]), LICENSE)
        with self.assertRaisesRegex(ValueError, "license changed"):
            upstream.snapshot(COMMIT, io.BytesIO(data), b"another license")

    @patch.object(upstream, "MIN_CODES", 1)
    def test_refuses_case_collisions_and_wrong_pin(self):
        mac = {"type": "MacBook Air", "name": "MacBook Air (M2, 2022)", "released": "2022-07-15"}
        archive = make_archive({"Mac/a": {**mac, "identifier": ["Mac14,2", "mac14,2"]}})
        with self.assertRaisesRegex(ValueError, "case-insensitive duplicate"):
            upstream.snapshot(COMMIT, io.BytesIO(archive), LICENSE)
        with self.assertRaisesRegex(ValueError, "pinned commit"):
            upstream.snapshot("b" * 40, io.BytesIO(archive), LICENSE)


class GeneratorTests(unittest.TestCase):
    def setUp(self):
        self.snapshot, self.decisions, self.products = (
            generate.modelcodes.read_json(generate.HERE / name)
            for name in ("upstream.json", "decisions.json", "products.json")
        )

    def test_reproducible_and_reviewed_aliases(self):
        files = generate.output(self.snapshot, self.decisions, self.products)
        generate.modelcodes.check_or_write(generate.ROOT, files, True, generate.HARDWARE, "appledb")
        reversed_codes = dict(reversed(list(self.snapshot["codes"].items())))
        self.assertEqual(files, generate.output({**self.snapshot, "codes": reversed_codes},
                                                self.decisions, self.products))
        rules = files[generate.RULES]
        self.assertIn('"Mac14,2": apple-macbook-air-m2-2022', rules)
        for code in ("AudioAccessory5,1", "AudioAccessorySingle5,1"):
            self.assertIn(f'"{code}": apple-homepod-mini', rules)
        self.assertNotIn('"Mac18,2":', rules)

    def test_common_qualifiers_and_year_range(self):
        names = generate.model_names(self.snapshot["codes"], self.decisions)
        self.assertEqual(names["MacPro7,1"], "Mac Pro (2019)")
        self.assertEqual(names["MacBookAir6,2"], "MacBook Air (13-inch, 2013–2014)")
        self.assertEqual(names["iMac10,1"], "iMac (Late 2009)")
        self.assertEqual(names["PowerBook2,1"], "iBook (1999–2000)")

    def test_unreviewed_or_changed_data_needs_a_decision(self):
        codes = self.snapshot["codes"]
        self.decisions.pop("PowerBook2,1")
        with self.assertRaisesRegex(ValueError, "variants disagree on the model name"):
            generate.model_names(codes, self.decisions)
        self.decisions["Mac18,2"]["upstream"] = []
        with self.assertRaisesRegex(ValueError, "no longer matches upstream"):
            generate.model_names(codes, self.decisions)

    def test_refuses_id_deletion_and_preserves_retired_products(self):
        product = "apple-macbook-air-m2-2022"
        files = generate.output(self.snapshot, self.decisions, self.products)
        removed = self.snapshot["codes"].pop("Mac14,2")
        retired = generate.output(self.snapshot, self.decisions, self.products)
        self.assertNotIn('"Mac14,2":', retired[generate.RULES])
        self.assertEqual(files[generate.HARDWARE / f"{product}.yaml"],
                         retired[generate.HARDWARE / f"{product}.yaml"])
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / generate.HARDWARE).mkdir(parents=True)
            generate.modelcodes.check_or_write(root, files, False, generate.HARDWARE, "appledb")
            missing = {path: value for path, value in files.items() if path.stem != product}
            with self.assertRaisesRegex(ValueError, "restore its stable product registry entry"):
                generate.modelcodes.check_or_write(root, missing, False, generate.HARDWARE, "appledb")
        self.snapshot["codes"]["Mac14,2"] = removed
        self.products.pop(product)
        with self.assertRaisesRegex(ValueError, "add Mac14,2 .* to the stable product registry"):
            generate.output(self.snapshot, self.decisions, self.products)

    def test_reports_changes_by_identifier(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertTrue(generate.modelcodes.compare(
                {"Mac14,2": self.snapshot["codes"]["Mac14,2"]}, {}, upstream.describe))
        self.assertIn("removed Mac14,2: MacBook Air", out.getvalue())
