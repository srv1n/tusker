#!/usr/bin/env python3
"""Offline fixed-cohort experiment planning/import/report. Never launches trials.
Limits are validated/reported, not enforced live: use a separately authorized
execution route which enforces spend, time and cancellation before live work.
"""
import argparse
import hashlib
import json
import math
from pathlib import Path
import statistics

SCHEMA = "tusker.work-experiment-plan/v1"

def identity(value):
    return "sha256:" + hashlib.sha256(json.dumps(value, sort_keys=True, separators=(",", ":")).encode()).hexdigest()

def positive(value):
    return isinstance(value, (int, float)) and not isinstance(value, bool) and math.isfinite(value) and value > 0

def validate_plan(plan):
    if plan.get("schema") != SCHEMA: raise ValueError("unsupported plan schema")
    for key in ("id", "suite_hash", "rubric_hash", "acceptance_hash", "environment", "seed", "execution_order"):
        if key not in plan or plan[key] in (None, "", "unknown"): raise ValueError("missing frozen " + key)
    cases = plan.get("cases", [])
    if not cases or len({x["id"] for x in cases}) != len(cases) or any(not x.get("hash") for x in cases):
        raise ValueError("unique frozen cases required")
    configs = plan.get("configurations", {})
    if set(configs) != {"baseline", "candidate"}: raise ValueError("two configurations required")
    a, b = configs["baseline"], configs["candidate"]
    critical = {"model", "harness", "instructions", "skills", "permissions", "effort"}
    if any(k not in c or c[k] in (None, "", "unknown") for c in (a,b) for k in critical):
        raise ValueError("unknown critical configuration")
    changed = [k for k in a.keys() | b.keys() if a.get(k) != b.get(k)]
    if changed != [plan.get("changed_factor")]: raise ValueError("exactly one declared changed factor required")
    for key in ("repetitions", "trial_limit", "per_trial_seconds", "total_seconds"):
        if not positive(plan.get(key)): raise ValueError("explicit positive limit required: " + key)
    if not isinstance(plan["repetitions"], int) or not isinstance(plan["trial_limit"], int): raise ValueError("trial counts must be integers")
    if plan["trial_limit"] < len(cases)*2*plan["repetitions"]: raise ValueError("trial limit below frozen cohort")
    ceiling = plan.get("resource_ceiling", {})
    if ceiling.get("unit") not in ("tokens", "api_equivalent_usd") or not positive(ceiling.get("amount")):
        raise ValueError("resource ceiling needs units and amount")
    if ceiling["unit"] == "api_equivalent_usd" and not ceiling.get("pricing_date"): raise ValueError("dated cached pricing required")
    return plan

def expected(plan):
    return {(c["id"], arm, n) for c in plan["cases"] for arm in ("baseline", "candidate") for n in range(1, plan["repetitions"]+1)}

def import_trials(plan, records):
    cohort = expected(plan); unique = {}
    for trial in records:
        key = (trial.get("case_id"), trial.get("arm"), trial.get("repetition"))
        if key not in cohort: raise ValueError("trial outside frozen cohort")
        arm = trial["arm"]
        required = {"plan_id": plan["id"], "plan_hash": identity(plan), "case_hash": next(c["hash"] for c in plan["cases"] if c["id"] == trial["case_id"]), "config_hash": identity(plan["configurations"][arm]), "rubric_hash": plan["rubric_hash"]}
        if any(trial.get(k) != v for k,v in required.items()): raise ValueError("trial frozen identity mismatch")
        if not trial.get("trial_id") or not trial.get("source_artifacts"): raise ValueError("trial identity and provenance required")
        if trial.get("status") not in ("completed", "failed", "cancelled", "unknown"): raise ValueError("invalid terminal status")
        if "accepted" in trial and trial["accepted"] is not None and not isinstance(trial["accepted"], bool): raise ValueError("acceptance must be boolean or unknown")
        score = trial.get("score")
        if score is not None and (not isinstance(score, (int,float)) or isinstance(score,bool) or not math.isfinite(score) or not 0 <= score <= 1): raise ValueError("invalid score")
        for field in ("tokens", "evaluation_tokens", "seconds", "api_equivalent_usd", "evaluation_api_equivalent_usd"):
            value = trial.get(field)
            if value is not None and (not isinstance(value,(int,float)) or isinstance(value,bool) or not math.isfinite(value) or value < 0): raise ValueError("invalid usage " + field)
        if key in unique and unique[key] != trial: raise ValueError("conflicting duplicate trial")
        if any(t["trial_id"] == trial["trial_id"] and k != key for k,t in unique.items()): raise ValueError("duplicate trial ID")
        unique[key] = trial
    return unique

def report(plan, records):
    validate_plan(plan); trials = import_trials(plan, records); cohort = expected(plan)
    rows = []
    for key in sorted(cohort):
        trial = trials.get(key)
        rows.append({"case_id": key[0], "arm": key[1], "repetition": key[2], "status": trial["status"] if trial else "missing", "score": trial.get("score") if trial else None, "accepted": trial.get("accepted") if trial else None, "source_artifacts": trial.get("source_artifacts", []) if trial else []})
    arms = {}
    for arm in ("baseline", "candidate"):
        arm_rows = [r for r in rows if r["arm"] == arm]; known = [t for k,t in trials.items() if k[1] == arm]
        scores = [r["score"] for r in arm_rows if r["status"] == "completed" and r["score"] is not None]
        accepted = sum(t.get("accepted") is True and t["status"] == "completed" for t in known)
        usage = {}
        for field in ("tokens", "evaluation_tokens", "api_equivalent_usd", "evaluation_api_equivalent_usd", "seconds"):
            values = [t.get(field) for t in known]
            usage[field] = {"recorded_total": sum(v for v in values if v is not None), "known_trials": sum(v is not None for v in values), "cohort_trials": len(arm_rows)}
        token_cost = usage["tokens"]["recorded_total"] + usage["evaluation_tokens"]["recorded_total"]
        arms[arm] = {"cohort_trials": len(arm_rows), "recorded_trials": len(known), "completed_scored": len(scores), "unscored_or_incomplete": len(arm_rows)-len(scores), "score_sum_over_frozen_cohort": sum(scores)/len(arm_rows), "observed_score_mean": statistics.mean(scores) if scores else None, "observed_score_stdev": statistics.stdev(scores) if len(scores)>1 else None, "accepted": accepted, "recorded_tokens_per_accepted": token_cost/accepted if accepted else None, "usage": usage}
    pairs = []; excluded = []
    for case in plan["cases"]:
        for n in range(1,plan["repetitions"]+1):
            pair = [trials.get((case["id"], arm,n)) for arm in ("baseline","candidate")]
            if all(t and t["status"] == "completed" and t.get("score") is not None for t in pair): pairs.append(pair[1]["score"]-pair[0]["score"])
            else: excluded.append({"case_id":case["id"], "repetition":n})
    ceiling = plan["resource_ceiling"]; field = "tokens" if ceiling["unit"] == "tokens" else "api_equivalent_usd"
    resource_known = sum(t.get(field) is not None and t.get("evaluation_"+field) is not None for t in trials.values())
    total = sum(t.get(field,0) or 0 for t in trials.values()) + sum(t.get("evaluation_"+field,0) or 0 for t in trials.values())
    seconds = sum(t.get("seconds",0) or 0 for t in trials.values())
    return {"plan_id":plan["id"], "plan_hash":identity(plan), "synthetic":plan.get("synthetic") is True, "warning": "Offline only: budgets are not enforced live. Subscription usage is not known cash cost. Tiny suites establish no universal winner or significance.", "arms":arms, "per_trial":rows, "matched_comparisons":len(pairs), "paired_mean_delta":statistics.mean(pairs) if pairs else None, "excluded_from_paired":excluded, "recorded_resource_total":total, "resource_unit":ceiling["unit"], "resource_coverage":{"known_trials":resource_known,"planned_trials":len(cohort)}, "resource_overrun":max(0,total-ceiling["amount"]), "total_time_overrun":max(0,seconds-plan["total_seconds"]), "per_trial_time_overruns":[t["trial_id"] for t in trials.values() if (t.get("seconds") or 0)>plan["per_trial_seconds"]]}

def main():
    parser=argparse.ArgumentParser(description=__doc__); parser.add_argument("command",choices=("plan","report","import")); parser.add_argument("--bundle",type=Path,required=True); parser.add_argument("--results",type=Path); parser.add_argument("--check",action="store_true"); args=parser.parse_args()
    try:
        plan=validate_plan(json.loads((args.bundle/"plan.json").read_text()))
        if args.command == "plan": result={"valid":True,"plan_hash":identity(plan),"expected_trials":len(expected(plan)),"warning":__doc__}
        else:
            saved=args.bundle/"trials.json"; records=json.loads(saved.read_text()) if saved.exists() else []
            if args.command == "import":
                if args.results is None: raise ValueError("--results required")
                records=list(import_trials(plan, records+json.loads(args.results.read_text())).values())
                if not args.check:
                    # Exclusive temporary sibling plus atomic replacement preserves original on validation failure.
                    temp=saved.with_suffix(".json.pending")
                    with temp.open("x") as out: json.dump(records,out,indent=2); out.write("\n")
                    temp.replace(saved)
            result=report(plan,records)
        print(json.dumps(result,indent=2)); return 0
    except (OSError,ValueError,KeyError,TypeError) as exc: parser.exit(1,str(exc)+"\n")
if __name__ == "__main__": raise SystemExit(main())
