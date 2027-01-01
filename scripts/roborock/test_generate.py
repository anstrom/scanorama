import contextlib
import io
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import generate
import upstream


class ParserTests(unittest.TestCase):
    @patch.object(upstream, "MIN_VACUUMS", 1)
    def test_reads_declarations_and_notes_without_executing_python(self):
        source = '''
raise RuntimeError("do not run")
ROBOROCK_V1 = "ROBOROCK.vacuum.v1"
ROBOROCK_Q7 = "roborock.vacuum.a40"
ROBOROCK_Q7PLUS = "roborock.vacuum.a40"
ROCKROBO_G10_SG = "roborock.vacuum.a30" # a variant
ROBOROCK_DYAD = "roborock.wetdryvac.a70"
SUPPORTED_VACUUMS = [ROBOROCK_Q7]
'''
        self.assertEqual(upstream.vacuum_codes(source), {
            "a30": [{"name": "ROCKROBO_G10_SG", "note": "a variant"}],
            "a40": [{"name": "ROBOROCK_Q7"}, {"name": "ROBOROCK_Q7PLUS"}],
            "v1": [{"name": "ROBOROCK_V1"}],
        })

    def test_rejects_unexpected_declarations(self):
        for source in (
            'ROBOROCK_MODEL = get_model()',
            'ROBOROCK_MODEL: str = "roborock.vacuum.a70"',
            'ROBOROCK_MODEL = OTHER = "roborock.vacuum.a70"',
            'if True:\n    ROBOROCK_MODEL = "roborock.vacuum.a70"',
            'ROBOROCK_MODEL = "roborock.vacuum.a70-extra"',
            'ROBOROCK_MODEL = "roborock.other.a70"',
            'NEW_PREFIX = "roborock.vacuum.a70"',
        ):
            with self.subTest(source=source), self.assertRaisesRegex(ValueError, "unexpected model declaration"):
                upstream.vacuum_codes(source)

    def test_rejects_duplicate_declaration(self):
        with self.assertRaisesRegex(ValueError, "duplicate.*a70"):
            upstream.vacuum_codes('ROBOROCK_MODEL = "roborock.vacuum.a70"\n' * 2)

    def test_rejects_small_or_invalid_source(self):
        with self.assertRaisesRegex(ValueError, "suspiciously small"):
            upstream.vacuum_codes('ROBOROCK_MODEL = "roborock.vacuum.a70"\n')
        with self.assertRaises(SyntaxError):
            upstream.vacuum_codes("ROBOROCK_MODEL =")
        with self.assertRaisesRegex(ValueError, "full upstream commit"):
            upstream.snapshot("main", "")

    def test_diff_reports_added_changed_removed_and_ignores_equal_entries(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            before = {"a1": [{"name": "Old"}], "a2": [{"name": "Before"}], "a4": [{"name": "Same"}]}
            after = {"a2": [{"name": "After"}], "a3": [{"name": "New"}], "a4": [{"name": "Same"}]}
            self.assertTrue(generate.modelcodes.compare(before, after, upstream.describe))
            self.assertFalse(generate.modelcodes.compare(before, before, upstream.describe))
        self.assertEqual(out.getvalue(), "removed a1: Old\nchanged a2: Before -> After\nadded   a3: New\n")


class GeneratorTests(unittest.TestCase):
    def setUp(self):
        self.snapshot = generate.read_json("upstream.json")
        self.decisions = generate.read_json("decisions.json")
        self.products = generate.read_json("products.json")
        self.product = generate.HARDWARE / "roborock-s8-pro-ultra.yaml"

    def render(self):
        return generate.output(self.snapshot, self.decisions, self.products)

    def test_reproducible_files_match_committed_output(self):
        files = self.render()
        self.snapshot["codes"] = dict(reversed(list(self.snapshot["codes"].items())))
        self.products = dict(reversed(list(self.products.items())))
        self.assertEqual(files, self.render())
        generate.check_or_write(generate.ROOT, files, check=True)

    def test_unreviewed_and_stale_decisions(self):
        del self.decisions["a40"]
        with self.assertRaisesRegex(ValueError, "review the names for a40"):
            self.render()
        self.decisions = generate.read_json("decisions.json")
        del self.snapshot["codes"]["a40"]
        with self.assertRaisesRegex(ValueError, "decision for a40 no longer matches"):
            self.render()
        self.snapshot = generate.read_json("upstream.json")
        self.snapshot["codes"]["a75"][0]["note"] = "different alias"
        with self.assertRaisesRegex(ValueError, "decision for a75 no longer matches"):
            self.render()

    def test_removed_code_preserves_its_product(self):
        before = self.render()
        del self.snapshot["codes"]["a70"]
        after = self.render()
        self.assertEqual(before[self.product], after[self.product])
        self.assertNotIn("a70:", after[generate.RULES])

    def test_upstream_name_change_requires_review_and_keeps_id(self):
        self.snapshot["codes"]["a70"] = [{"name": "ROBOROCK_NEW_NAME"}]
        with self.assertRaisesRegex(ValueError, "review the change for stable product roborock-s8-pro-ultra"):
            self.render()
        self.decisions["a70"] = {
            "upstream": self.snapshot["codes"]["a70"],
            "model": "S8 Pro Ultra",
            "reason": "Review determined the new name refers to the same product.",
        }
        self.assertIn(self.product, self.render())

    def test_two_codes_for_one_model_and_new_code_requires_review(self):
        records = [{"name": "ROBOROCK_OTHER_NAME"}]
        self.snapshot["codes"]["a700"] = records
        self.decisions["a700"] = {"upstream": records, "model": "S8 Pro Ultra", "reason": "Another code."}
        with self.assertRaisesRegex(ValueError, "add a700 .* to the stable product registry"):
            self.render()
        self.products["roborock-s8-pro-ultra"]["codes"].append("a700")
        files = self.render()
        self.assertIn("a70: roborock-s8-pro-ultra\n", files[generate.RULES])
        self.assertIn("a700: roborock-s8-pro-ultra\n", files[generate.RULES])
        self.assertEqual(len(self.products) + 1, len(files))
        self.products["roborock-s8"]["codes"].append("a700")
        with self.assertRaisesRegex(ValueError, "duplicate code a700"):
            self.render()

    def test_drift_detects_changes_and_refuses_to_drop_generated_product(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / generate.HARDWARE).mkdir(parents=True)
            files = self.render()
            generate.check_or_write(root, files, check=False)
            (root / self.product).write_text(files[self.product] + "# changed\n")
            with self.assertRaisesRegex(ValueError, "run make roborock-generate"):
                generate.check_or_write(root, files, check=True)
            without_product = files.copy()
            del without_product[self.product]
            with self.assertRaisesRegex(ValueError, "would disappear"):
                generate.check_or_write(root, without_product, check=False)


if __name__ == "__main__":
    unittest.main()
