#!/usr/bin/env python3
"""Compare a sanitized saved measurement with an independently authored ledger."""
import argparse
from datetime import datetime
import json
import hashlib
import re
from pathlib import Path
import sys


def audit(bundle):
    bundle = Path(bundle)
    def read(name):
        return json.loads((bundle / name).read_text())
    cohort, ledger, report, intervention = [read(n) for n in ("cohort.json", "ledger.json", "report.json", "intervention.json")]
    errors = []
    def check(ok, message):
        if not ok:
            errors.append(message)
    check(report.get("complete") == ledger.get("report_complete"), "overall coverage completeness mismatch")
    for key, expected_value in ledger.get("metric_expectations", {}).items():
        check(report.get("metrics", {}).get(key) == expected_value, "metric summary mismatch: " + key)
    check(report.get("schema") == "tusker.work-measurement/v1", "unsupported report schema")
    check(ledger.get("schema") == "tusker.work-measurement-audit/v1", "unsupported audit schema")
    check(report.get("project_id") == ledger.get("project_id") == cohort.get("project_id"), "project identity mismatch")
    selected = [t["task_id"] for t in cohort["tasks"]]
    check(0 < len(selected) <= 100 and len(set(selected)) == len(selected), "invalid selected cohort size or duplicate selection")
    try:
        audited_at = datetime.fromisoformat(ledger["audited_before_report_at"].replace("Z", "+00:00"))
        captured_at = datetime.fromisoformat(report["captured_at"].replace("Z", "+00:00"))
        check(audited_at <= captured_at, "ledger was not authored before report capture")
    except (KeyError, TypeError, ValueError):
        check(False, "missing or invalid audit/capture timestamp")
    expected = {t["task_id"]: t for t in ledger["tasks"]}
    rows = report.get("tasks") or []
    actual = {t["task_id"]: t for t in rows}
    check(len(actual) == len(rows), "duplicate task rows")
    check(set(selected) == set(expected) == set(actual) == set(report.get("task_ids", [])), "missing or unexpected task rows")
    check(bool(cohort.get("exclusions")), "selection lacks explicit exclusions")
    for t in cohort["tasks"]:
        check(bool(t.get("include_reason") and t.get("task_source") and t.get("task_content_id")), "selection/source chain missing: " + t["task_id"])
    for task_id, wanted in expected.items():
        if task_id not in actual:
            continue
        task = actual[task_id]
        check(task.get("state") == wanted["state"], task_id + ": task state mismatch")
        attempts = task.get("attempts") or []
        got = {a["attempt_id"]: a for a in attempts}
        want = {a["attempt_id"]: a for a in wanted["attempts"]}
        check(len(got) == len(attempts) and set(got) == set(want), task_id + ": attempt count/identity mismatch")
        coverage = "linked" if attempts else "missing"
        check(coverage == wanted["coverage"], task_id + ": coverage mismatch")
        for attempt_id, a in want.items():
            if attempt_id not in got:
                continue
            row = got[attempt_id]
            prefix = task_id + "/" + attempt_id
            check(row.get("outcome") == a["outcome"], prefix + ": outcome mismatch")
            check(row.get("attribution", {}).get("state") == "linked", prefix + ": managed attribution mismatch")
            usage = row.get("usage") or []
            check(len(usage) == a["usage_rows"], prefix + ": usage/turn count mismatch")
            check(len({u["id"] for u in usage}) == len(usage), prefix + ": duplicate usage identity")
            for field, expected_key in (("input_tokens", "positive_input_sum"), ("output_tokens", "positive_output_sum"), ("total_tokens", "positive_total_sum")):
                total = sum(u.get(field, {}).get("value") or 0 for u in usage)
                check(total == a[expected_key], prefix + ": " + field + " sum mismatch")
            unknown = sum(u.get("input_tokens", {}).get("value") is None for u in usage)
            check(unknown == a["unknown_input_rows"], prefix + ": missing usage coverage mismatch")
            missing = sum(s.get("availability") == "missing" and s.get("reason") == "artifact_unavailable" for s in row.get("sources", []))
            check(missing == a["missing_artifacts"], prefix + ": artifact availability mismatch")
        for source in wanted.get("selected_sources", []):
            row = got.get(source["attempt_id"], {})
            matches = [s for u in row.get("usage", []) for s in u.get("sources", []) if s.get("turn_id") == source["turn_id"]]
            check(any(s.get("content_id") == source["content_id"] for s in matches), task_id + ": source content identity mismatch")
    def private_paths(value):
        if isinstance(value, dict):
            return any((k == "file" and isinstance(v, str) and (v.startswith("/") or v.startswith("file:"))) or private_paths(v) for k, v in value.items())
        if isinstance(value, list):
            return any(private_paths(v) for v in value)
        return False
    check(not private_paths(report), "report exports private absolute source paths")
    for key in ("fix_task", "owner_seam", "expected_outcome", "success_measure", "quality_guardrail", "follow_up_cohort", "evidence"):
        check(bool(intervention.get(key)), "intervention missing " + key)
    check(bool(re.fullmatch(r"[A-Z][A-Z0-9]*-T-[0-9]{4}", intervention.get("fix_task", ""))), "intervention fix task identity invalid")
    check(intervention.get("application_status") == "not_applied", "baseline must not fabricate application")
    return errors, len(selected)


def sanitize_report(raw, resolution):
    """Replace private locators without changing content identities or observations."""
    if isinstance(raw, dict):
        result = {}
        for key, value in raw.items():
            if key == "file" and isinstance(value, str) and value.startswith("/"):
                opaque = "source:" + hashlib.sha256(value.encode()).hexdigest()
                resolution[opaque] = value
                result[key] = opaque
            else:
                result[key] = sanitize_report(value, resolution)
        return result
    if isinstance(raw, list):
        return [sanitize_report(value, resolution) for value in raw]
    return raw


def audit_pilot(bundle, feedback=None):
    """Strict offline prerequisite/evidence audit; pending work never passes."""
    bundle = Path(bundle)
    read = lambda name: json.loads((bundle / name).read_text())
    protocol, freeze, pilot = (read(name) for name in ("protocol.json", "freeze.json", "pilot.json"))
    errors = []
    def check(ok, message):
        if not ok:
            errors.append(message)
    def digest(path):
        return "sha256:" + hashlib.sha256(path.read_bytes()).hexdigest()
    def time(value):
        parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
        if parsed.tzinfo is None:
            raise ValueError("timestamp needs timezone")
        return parsed
    def evidence(ref):
        if not isinstance(ref, dict) or not ref.get("path") or not ref.get("sha256"):
            return False
        path = (bundle / ref["path"]).resolve()
        if not path.is_relative_to(bundle.resolve()) or not path.is_file():
            return False
        return digest(path) == ref["sha256"]
    check(protocol.get("schema") == "tusker.work-measurement-pilot-protocol/v1", "unsupported pilot protocol schema")
    check(pilot.get("schema") == "tusker.work-measurement-pilot/v1", "unsupported pilot schema")
    check(freeze.get("schema") == "tusker.work-measurement-pilot-freeze/v1", "unsupported freeze schema")
    check(freeze.get("protocol_hash") == digest(bundle / "protocol.json"), "frozen protocol hash mismatch")
    check(freeze.get("rubric_hash") == digest(bundle / "rubric.txt"), "frozen rubric hash mismatch")
    frozen_at = time(protocol["frozen_at"])
    check(freeze.get("frozen_at") == protocol["frozen_at"], "freeze timestamp mismatch")
    check(protocol.get("candidate_outcomes_inspected") is False, "protocol inspected candidate outcomes before freeze")
    check(protocol.get("pilot_id") == pilot.get("pilot_id"), "pilot identity mismatch")
    check(protocol.get("fresh_eligibility", {}).get("minimum_tasks", 0) >= 5, "protocol requires fewer than five fresh tasks")
    check(bool(protocol.get("primary_measure") and protocol.get("evaluator_version") and protocol.get("quality_guardrails")), "protocol lacks fixed measure/evaluator/guardrails")
    root = Path(__file__).resolve().parents[1]
    for ref in protocol.get("baseline_refs", []):
        path = (root / ref.get("path", "")).resolve()
        check(path.is_relative_to(root) and path.is_file() and digest(path) == ref.get("sha256"), "frozen baseline input mismatch: " + ref.get("path", ""))
    check(bool(protocol.get("baseline_refs")), "missing frozen baseline references")
    application = pilot.get("application") or {}
    applied = bool(application.get("commit") and application.get("config_revision") and application.get("proposal_id") and evidence(application.get("source")))
    check(applied, "missing actual application evidence (commit/config/proposal/source)")
    applied_at = None
    if applied:
        applied_at = time(application["applied_at"])
        check(applied_at >= frozen_at, "application preceded protocol freeze")
        check(application.get("fix_task") == protocol.get("fix_task"), "application fix task mismatch")
    groups = {"held_out": pilot.get("held_out") or [], "fresh_tasks": pilot.get("fresh_tasks") or []}
    check(bool(groups["held_out"]), "missing held-out paired evidence")
    check(len(groups["fresh_tasks"]) >= max(5, protocol.get("fresh_eligibility", {}).get("minimum_tasks", 5)), "missing fresh evidence: need at least five eligible normal tasks")
    seen, observations, zero, absent, mismatches, baseline_mismatches = set(), 0, 0, 0, 0, 0
    fresh_zero, fresh_absent = 0, 0
    for group, rows in groups.items():
        for row in rows:
            identity = row.get("task_id") if group == "fresh_tasks" else row.get("case_id")
            check(bool(identity) and identity not in seen, "missing or duplicate pilot case/task identity")
            seen.add(identity)
            check(row.get("synthetic") is False, "synthetic pilot evidence cannot establish actual benefit")
            check(evidence(row.get("source")), "missing or mismatched pilot source evidence: " + str(identity))
            check(row.get("evaluator_version") == protocol["evaluator_version"], "pilot evaluator version changed")
            if group == "fresh_tasks":
                check(bool(row.get("observations")), "fresh task lacks measured observations: " + str(identity))
                check(row.get("normal_work") is True and row.get("eligible") is True and not str(identity).startswith("WMI-"), "ineligible fresh task: " + str(identity))
                check(bool(row.get("attempts")) and row.get("all_attempts_included") is True, "fresh task omits attempt outcomes")
                check(applied_at is not None and time(row["started_at"]) >= applied_at, "fresh task started before application or application missing")
            else:
                check(bool(row.get("input_hash") and row.get("baseline_config") and row.get("candidate_config")), "held-out input/config identity missing")
                check(time(row["frozen_at"]) <= time(row["evaluated_at"]) and time(row["evaluated_at"]) >= frozen_at, "held-out inputs not frozen before evaluation or evaluation preceded protocol")
                check(row.get("independently_reviewed") is True, "held-out source labels not independently reviewed")
            for observation in row.get("observations") or []:
                observations += 1
                kind = observation.get("source_kind")
                expected = observation.get("expected_value")
                check(kind in {"zero", "positive", "absent", "malformed"}, "invalid source observation kind")
                check(evidence(observation.get("source")), "observation lacks source identity")
                check((kind == "zero" and expected == 0 and type(expected) is int) or (kind == "positive" and type(expected) is int and expected > 0) or (kind in {"absent", "malformed"} and expected is None), "source observation and expected value disagree")
                zero += kind == "zero"
                absent += kind in {"absent", "malformed"}
                if group == "fresh_tasks":
                    fresh_zero += kind == "zero"
                    fresh_absent += kind in {"absent", "malformed"}
                equal = all(observation.get(stage) == expected and type(observation.get(stage)) is type(expected) for stage in ("parsed", "stored", "exported")) and all(stage in observation for stage in ("parsed", "stored", "exported"))
                mismatches += not equal
                check("baseline_exported" in observation, "observation lacks aligned baseline output")
                baseline_mismatches += not ("baseline_exported" in observation and observation["baseline_exported"] == expected and type(observation["baseline_exported"]) is type(expected))
    check(zero > 0 and absent > 0, "missing qualifying zero and absent/malformed observations")
    check(fresh_zero > 0 and fresh_absent > 0, "fresh tasks lack qualifying zero and absent/malformed observations")
    for guardrail in protocol.get("quality_guardrails", []):
        check(pilot.get("guardrails", {}).get(guardrail) is True, "quality guardrail missing or breached: " + guardrail)
    usage = pilot.get("evaluation_usage") or {}
    check(all(key in usage for key in ("tokens", "cost", "currency")), "evaluation usage availability missing")
    for key in ("tokens", "cost"):
        value = usage.get(key)
        check(value is None or (type(value) in (int, float) and value >= 0 and value < float("inf")), "invalid evaluation usage: " + key)
    check(usage.get("cost") is None or bool(usage.get("currency")), "observed evaluation cost needs currency")
    result = pilot.get("result") or {}
    check(result.get("observation_count") == observations and result.get("mismatches") == mismatches and result.get("baseline_mismatches") == baseline_mismatches, "result disagrees with computed observations")
    check(result.get("recommendation") in {"keep", "revise", "revert_separately", "gather_more_data"}, "missing evidence-based recommendation")
    computed_effect = "improved" if mismatches < baseline_mismatches else "regressed" if mismatches > baseline_mismatches else "inconclusive"
    check(result.get("effect") == computed_effect, "effect disagrees with aligned mismatch counts (pending is not inconclusive)")
    check(result.get("causal_claim") is False and result.get("monetary_claim") is False and bool(result.get("limitations")), "unsupported causal/monetary claim or missing uncertainty")
    if feedback is not None:
        proposal = application.get("proposal_id")
        candidates = list(Path(feedback).rglob("*.md")) if Path(feedback).is_dir() else []
        records = []
        for path in candidates:
            body = path.read_text()
            if body.startswith("---\n"):
                pieces = body.split("---", 2)
                body = pieces[2] if len(pieces) == 3 else ""
            try:
                record = json.loads(body)
            except ValueError:
                continue
            if record.get("schema") == "tusker.feedback-improvement/v1" and record.get("id") == proposal:
                records.append(record)
        check(len(records) == 1, "existing improvement record not found or duplicated")
        if len(records) == 1:
            record = records[0]
            check((record.get("application") or {}).get("reference") == application.get("commit"), "improvement application reference mismatch")
            measurement = record.get("measurement") or {}
            check(measurement.get("outcome") == result.get("effect"), "improvement effect mismatch")
            check(measurement.get("cohort") == pilot["pilot_id"] and bool(measurement.get("report")), "improvement record lacks pilot/report reference")
    return errors, len(groups["fresh_tasks"])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bundle", required=True, type=Path)
    parser.add_argument("--pilot", action="store_true", help="Require completed real pilot prerequisites and evidence")
    parser.add_argument("--check-feedback", type=Path, help="Read-only cross-check of existing improvement record")
    parser.add_argument("--sanitize-report", type=Path, help="Sanitize one locally captured JSON report before auditing it")
    args = parser.parse_args()
    if args.sanitize_report:
        try:
            resolution = {}
            report = sanitize_report(json.loads(args.sanitize_report.read_text()), resolution)
            (args.bundle / "report.json").write_text(json.dumps(report, indent=2) + "\n")
            local = args.bundle / "local-resolution.json"
            local.write_text(json.dumps(resolution, indent=2) + "\n")
            local.chmod(0o600)
        except (OSError, TypeError, ValueError) as exc:
            print("sanitize failed: " + str(exc), file=sys.stderr)
            return 1
    try:
        errors, count = audit_pilot(args.bundle, args.check_feedback) if args.pilot else audit(args.bundle)
    except (OSError, KeyError, TypeError, ValueError) as exc:
        print("audit failed: " + str(exc), file=sys.stderr)
        return 1
    if errors:
        print("audit failed:\n" + "\n".join("- " + error for error in errors), file=sys.stderr)
        return 1
    print(f"Audited {count} real fresh tasks; pilot prerequisites reconcile." if args.pilot else f"Audited {count} real selected tasks; independent ledger reconciles with saved report.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
