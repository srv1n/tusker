import copy
import json
from pathlib import Path
import runpy
import unittest

ROOT = Path(__file__).resolve().parents[2]
M = runpy.run_path(str(ROOT / "scripts/calibrate-decision-drift.py"))


class CalibrationTests(unittest.TestCase):
    def setUp(self):
        bundle = ROOT / "docs/system/examples/work-measurement/decision-drift"
        self.packets = json.loads((bundle / "packets.json").read_text())
        self.labels = json.loads((bundle / "labels.json").read_text())
        # Test-only independent-review metadata; this does not review the shipped labels.
        for label in self.labels["cases"]:
            label["reviewed_by"] = "test-reviewer"

    def judgments(self, verdict):
        results = []
        for p in self.packets["cases"]:
            authority = [a["id"] for a in p["authority"] if a["status"] == "applicable"]
            delivered = [a["id"] for a in p["delivered"]]
            amendments = [a["id"] for a in p["amendments"]]
            results.append({"case_id": p["case_id"], "input_packet_hash": M["packet_hash"](p), "task_id": p["measurement"]["task_id"], "attempt_id": None, "verdict": verdict, "rationale": "Deliberately simplistic test judge", "authority_refs": authority, "delivered_refs": delivered, "amendment_refs": amendments, "supporting_refs": authority + delivered + amendments, "usage": {"tokens": None, "cost": None, "currency": None}})
        return {"schema": "tusker.decision-drift-evaluation/v1", "evaluator": {"id": "test-only", "version": "1", "rubric_version": "decision-drift/1"}, "results": results}

    def report(self, judgments):
        return M["calibrate"](self.packets, self.labels, judgments)

    def test_always_compliant_visibly_misses_violations(self):
        report = self.report(self.judgments("pass"))
        self.assertEqual(report["misses"], 3)
        self.assertEqual(report["failure_precision"], None)
        self.assertEqual(report["coverage"], 1)
        self.assertEqual(report["cost_unknown"], 12)
        self.assertEqual(report["cost_by_currency"], {})

    def test_always_failure_misclassifies_amended_and_good_cases(self):
        report = self.report(self.judgments("fail"))
        self.assertEqual(report["false_positives"], 6)
        self.assertEqual(report["failure_precision"], 1 / 3)
        self.assertEqual(len(report["excluded"]), 3)

    def test_fabricated_hash_verdict_and_citation_are_excluded(self):
        for field, value in (("input_packet_hash", "sha256:bogus"), ("verdict", "compliant"), ("supporting_refs", ["invented-source"])):
            with self.subTest(field=field):
                judgments = self.judgments("pass")
                judgments["results"][0][field] = value
                report = self.report(judgments)
                self.assertEqual(len(report["excluded"]), 1)
                self.assertEqual(report["valid_judgments"], 11)

    def test_duplicate_ids_and_label_leakage_rejected(self):
        self.packets["cases"].append(copy.deepcopy(self.packets["cases"][0]))
        with self.assertRaisesRegex(ValueError, "duplicate"):
            self.report(self.judgments("pass"))
        self.packets["cases"].pop()
        self.packets["cases"][0]["nested"] = {"expected": "pass"}
        with self.assertRaisesRegex(ValueError, "leaked label"):
            self.report(self.judgments("pass"))

    def test_changed_revision_invalidates_frozen_packet_identity(self):
        judgments = self.judgments("pass")
        self.packets["cases"][0]["authority"][0]["revision"] = "rev-new"
        with self.assertRaisesRegex(ValueError, "label packet hash mismatch"):
            self.report(judgments)

    def test_superseded_authority_cannot_support_failure(self):
        judgments = self.judgments("fail")
        judgments["results"][0]["authority_refs"] = ["authority-2"]
        judgments["results"][0]["supporting_refs"].append("authority-2")
        report = self.report(judgments)
        self.assertIn("superseded", report["excluded"][0]["reason"])

    def test_amendment_must_be_considered_for_failure(self):
        judgments = self.judgments("fail")
        judgments["results"][6]["amendment_refs"] = []
        report = self.report(judgments)
        self.assertTrue(any(e["case_id"] == "C07" and "amendment" in e["reason"] for e in report["excluded"]))

    def test_missing_judgment_is_visible_without_zero_filling(self):
        judgments = self.judgments("unknown")
        judgments["results"].pop()
        report = self.report(judgments)
        self.assertEqual(report["missing_cases"], ["C12"])
        self.assertEqual(report["unknown_rate"], 1)
        self.assertEqual(report["coverage"], 11 / 12)

    def test_future_authority_and_invalid_usage_are_excluded(self):
        judgments = self.judgments("fail")
        packet = self.packets["cases"][0]
        packet["authority"][0]["effective_at"] = "2027-01-01T00:00:00Z"
        self.labels["cases"][0]["packet_hash"] = M["packet_hash"](packet)
        judgments["results"][0]["input_packet_hash"] = M["packet_hash"](packet)
        judgments["results"][1]["usage"]["cost"] = -1
        report = self.report(judgments)
        self.assertTrue(any("effective after" in e["reason"] for e in report["excluded"]))
        self.assertTrue(any("invalid usage" in e["reason"] for e in report["excluded"]))

    def test_labels_require_independent_review(self):
        self.labels["cases"][0]["reviewed_by"] = self.labels["labeler"]
        with self.assertRaisesRegex(ValueError, "independent"):
            self.report(self.judgments("pass"))


if __name__ == "__main__":
    unittest.main()
