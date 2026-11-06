import copy
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

SPEC = importlib.util.spec_from_file_location("audit_work_measurement", Path(__file__).parents[1] / "audit-work-measurement.py")
AUDIT = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(AUDIT)


class AuditWorkMeasurementTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.bundle = Path(self.temp.name)
        source = {"turn_id": "t1", "content_id": "sha256:independent", "file": "source:opaque"}
        usage = {"id": "a:t1", "input_tokens": {"value": None}, "output_tokens": {"value": 3}, "total_tokens": {"value": 3}, "sources": [source]}
        self.report = {"schema": "tusker.work-measurement/v1", "complete": False, "metrics": {"attempts": 1}, "captured_at": "2026-11-06T11:00:00Z", "project_id": "p", "task_ids": ["T"], "tasks": [{"task_id": "T", "state": "done", "attempts": [{"attempt_id": "a", "outcome": "failed", "attribution": {"state": "linked"}, "usage": [usage], "sources": [{"availability": "missing", "reason": "artifact_unavailable"}]}]}]}
        self.ledger = {"schema": "tusker.work-measurement-audit/v1", "report_complete": False, "metric_expectations": {"attempts": 1}, "audited_before_report_at": "2026-11-06T10:00:00Z", "project_id": "p", "tasks": [{"task_id": "T", "state": "done", "coverage": "linked", "attempts": [{"attempt_id": "a", "outcome": "failed", "usage_rows": 1, "positive_input_sum": 0, "positive_output_sum": 3, "positive_total_sum": 3, "unknown_input_rows": 1, "missing_artifacts": 1}], "selected_sources": [{"attempt_id": "a", "turn_id": "t1", "content_id": "sha256:independent"}]}]}
        self.cohort = {"project_id": "p", "tasks": [{"task_id": "T", "include_reason": "unsuccessful retained", "task_source": ".tusker/work/tasks/T.md", "task_content_id": "sha256:task"}], "exclusions": [{"ids": "other", "reason": "bounded sample"}]}
        self.intervention = {k: "observed" for k in ("fix_task", "owner_seam", "expected_outcome", "success_measure", "quality_guardrail", "follow_up_cohort", "evidence")}
        self.intervention["application_status"] = "not_applied"
        self.intervention["fix_task"] = "FIX-T-0001"

    def run_audit(self):
        for name, obj in (("report", self.report), ("ledger", self.ledger), ("cohort", self.cohort), ("intervention", self.intervention)):
            (self.bundle / (name + ".json")).write_text(json.dumps(obj))
        return AUDIT.audit(self.bundle)[0]

    def test_independently_specified_values_match(self):
        self.assertEqual([], self.run_audit())

    def test_deliberate_discrepancies_fail(self):
        changes = [
            lambda r: r.update(complete=True),
            lambda r: r["metrics"].update(attempts=2),
            lambda r: r["tasks"].clear(),
            lambda r: r["tasks"][0]["attempts"].clear(),
            lambda r: r["tasks"][0]["attempts"][0]["attribution"].update(state="missing"),
            lambda r: r["tasks"][0]["attempts"][0]["usage"][0]["output_tokens"].update(value=4),
            lambda r: r["tasks"][0]["attempts"][0]["usage"][0]["input_tokens"].update(value=0),
            lambda r: r["tasks"][0]["attempts"][0]["usage"][0]["sources"][0].update(content_id="sha256:wrong"),
            lambda r: r["tasks"][0]["attempts"][0]["sources"].clear(),
            lambda r: r["tasks"][0]["attempts"][0]["usage"].append(copy.deepcopy(r["tasks"][0]["attempts"][0]["usage"][0])),
            lambda r: r["tasks"][0]["attempts"][0]["usage"][0]["sources"][0].update(file="/private/transcript"),
        ]
        original = copy.deepcopy(self.report)
        for change in changes:
            with self.subTest(change=change):
                self.report = copy.deepcopy(original)
                change(self.report)
                self.assertTrue(self.run_audit())

    def test_intervention_must_be_concrete(self):
        del self.intervention["fix_task"]
        self.assertIn("intervention missing fix_task", self.run_audit())

    def test_ledger_after_capture_is_not_independent_baseline(self):
        self.ledger["audited_before_report_at"] = "2026-11-07T10:00:00Z"
        self.assertIn("ledger was not authored before report capture", self.run_audit())

    def test_sanitization_retains_source_identity_and_observed_zero(self):
        source = {"file": "/private/local/log", "content_id": "sha256:content", "value": 0}
        resolution = {}
        cleaned = AUDIT.sanitize_report({"sources": [source]}, resolution)
        output = cleaned["sources"][0]
        self.assertTrue(output["file"].startswith("source:"))
        self.assertEqual("sha256:content", output["content_id"])
        self.assertEqual(0, output["value"])
        self.assertEqual("/private/local/log", resolution[output["file"]])
        self.assertEqual("/private/local/log", source["file"])


class PilotAuditTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.bundle = Path(self.temp.name)
        original = Path(__file__).resolve().parents[2] / "docs/system/examples/work-measurement/improvement-pilot"
        for name in ("protocol.json", "freeze.json", "rubric.txt", "pilot.json"):
            (self.bundle / name).write_bytes((original / name).read_bytes())
        self.pilot = json.loads((self.bundle / "pilot.json").read_text())

    def run_pilot(self):
        (self.bundle / "pilot.json").write_text(json.dumps(self.pilot))
        return AUDIT.audit_pilot(self.bundle)[0]

    def completed_test_fixture(self):
        # Test harness data only; never exported as actual pilot evidence.
        import hashlib
        (self.bundle / "receipt.txt").write_text("test-only independent source")
        ref = {"path": "receipt.txt", "sha256": "sha256:" + hashlib.sha256((self.bundle / "receipt.txt").read_bytes()).hexdigest()}
        self.pilot["application"] = {"commit": "test-commit", "config_revision": "test-config", "proposal_id": "test-proposal", "source": ref, "applied_at": "2030-01-01T00:00:00Z", "fix_task": "WMI-T-0014"}
        observations = [{"source_kind": "zero", "expected_value": 0, "baseline_exported": None, "parsed": 0, "stored": 0, "exported": 0, "source": ref}, {"source_kind": "absent", "expected_value": None, "baseline_exported": None, "parsed": None, "stored": None, "exported": None, "source": ref}]
        base = {"synthetic": False, "source": ref, "evaluator_version": "usage-presence-pilot/1", "observations": observations}
        self.pilot["held_out"] = [dict(copy.deepcopy(base), case_id="H1", input_hash=ref["sha256"], baseline_config="before", candidate_config="after", frozen_at="2029-01-01T00:00:00Z", evaluated_at="2030-01-02T00:00:00Z", independently_reviewed=True)]
        self.pilot["fresh_tasks"] = [dict(copy.deepcopy(base), task_id="ABC-T-" + str(i), normal_work=True, eligible=True, all_attempts_included=True, attempts=[{"id": "a", "outcome": "failed"}], started_at="2030-01-02T00:00:00Z") for i in range(5)]
        self.pilot["guardrails"] = {key: True for key in self.pilot["guardrails"]}
        self.pilot["result"] = {"observation_count": 12, "mismatches": 0, "baseline_mismatches": 6, "effect": "improved", "recommendation": "keep", "causal_claim": False, "monetary_claim": False, "limitations": "Test only, no real pilot inference"}

    def test_pending_is_not_completed_inconclusive(self):
        errors = self.run_pilot()
        self.assertTrue(any("missing actual application" in e for e in errors))
        self.assertIn("missing held-out paired evidence", errors)
        self.assertTrue(any("five eligible" in e for e in errors))

    def test_complete_test_only_contract_reconciles(self):
        self.completed_test_fixture()
        self.assertEqual([], self.run_pilot())

    def test_each_fresh_task_needs_measured_observations(self):
        self.completed_test_fixture()
        self.pilot["fresh_tasks"][0]["observations"] = []
        self.pilot["result"].update(observation_count=10, baseline_mismatches=5)
        errors = self.run_pilot()
        self.assertEqual(["fresh task lacks measured observations: ABC-T-0"], errors)

    def test_held_out_coverage_cannot_replace_fresh_qualifying_observations(self):
        for retained_kind, baseline_mismatches in (("zero", 6), ("absent", 1)):
            with self.subTest(retained_kind=retained_kind):
                self.completed_test_fixture()
                for row in self.pilot["fresh_tasks"]:
                    row["observations"] = [o for o in row["observations"] if o["source_kind"] == retained_kind]
                self.pilot["result"].update(observation_count=7, baseline_mismatches=baseline_mismatches)
                self.assertEqual(["fresh tasks lack qualifying zero and absent/malformed observations"], self.run_pilot())

    def test_baseline_boolean_is_not_observed_numeric_zero(self):
        self.completed_test_fixture()
        observation = self.pilot["held_out"][0]["observations"][0]
        observation["baseline_exported"] = False
        self.pilot["result"].update(baseline_mismatches=5)
        self.assertIn("result disagrees with computed observations", self.run_pilot())
        self.pilot["result"].update(baseline_mismatches=6)
        self.assertEqual([], self.run_pilot())
        observation["baseline_exported"] = 0
        self.pilot["result"].update(baseline_mismatches=5)
        self.assertEqual([], self.run_pilot())

    def test_leakage_synthetic_missing_guardrail_and_computed_result(self):
        self.completed_test_fixture()
        baseline = copy.deepcopy(self.pilot)
        changes = [lambda p: p["fresh_tasks"][0].update(synthetic=True), lambda p: p["guardrails"].update(historical_unknown_preserved=False), lambda p: p["result"].update(mismatches=99), lambda p: p["application"].update(source={}), lambda p: p["fresh_tasks"][0].update(started_at="2020-01-01T00:00:00Z"), lambda p: p["fresh_tasks"][0]["observations"][0].update(exported=None)]
        for change in changes:
            with self.subTest(change=change):
                self.pilot = copy.deepcopy(baseline)
                change(self.pilot)
                self.assertTrue(self.run_pilot())

    def test_frozen_rubric_and_protocol_mutations_rejected(self):
        self.completed_test_fixture()
        (self.bundle / "rubric.txt").write_text("post-outcome revised rubric")
        self.assertIn("frozen rubric hash mismatch", self.run_pilot())
        protocol = json.loads((self.bundle / "protocol.json").read_text())
        protocol["candidate_outcomes_inspected"] = True
        (self.bundle / "protocol.json").write_text(json.dumps(protocol))
        self.assertIn("frozen protocol hash mismatch", self.run_pilot())
        self.assertIn("protocol inspected candidate outcomes before freeze", self.run_pilot())
