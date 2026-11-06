#!/usr/bin/env python3
"""Validate frozen benchmark manifests offline; never execute acceptance/setup."""
import argparse
import hashlib
import json
import re
from pathlib import Path
import subprocess

SCHEMA = "tusker.work-benchmark-case/v1"

def digest(path):
    return "sha256:" + hashlib.sha256(path.read_bytes()).hexdigest()

def safe(root, name):
    if not isinstance(name, str) or not name or Path(name).is_absolute() or ".." in Path(name).parts:
        raise ValueError("unsafe relative path: " + str(name))
    path = (root / name).resolve()
    if not path.is_relative_to(root.resolve()):
        raise ValueError("path escapes bundle: " + name)
    return path

def validate_case(case, root, repo=None):
    reasons = []
    for key in ("id", "source_tasks", "task_class", "context", "configuration", "environment", "acceptance", "expected_outcomes"):
        if not case.get(key): reasons.append("missing " + key)
    if case.get("schema") != SCHEMA: reasons.append("unsupported case schema")
    if case.get("type") not in ("faithful", "distilled"): reasons.append("invalid case type")
    if case.get("type") == "distilled" and not case.get("removed_or_synthesized"):
        reasons.append("distillation must declare removed/synthesized material")
    config = case.get("configuration", {})
    if not isinstance(config, dict) or any(not config.get(k) or config[k] == "unknown" for k in ("model", "harness", "instructions", "permissions")):
        reasons.append("unknown critical configuration")
    groups = {}
    for group in ("candidate_files", "evaluation_files"):
        paths, hashes = set(), set()
        for entry in case.get(group, []):
            try:
                path = safe(root, entry["path"])
                if not path.is_file(): reasons.append("unavailable fixture: " + entry["path"])
                elif digest(path) != entry.get("hash"): reasons.append("changed fixture hash: " + entry["path"])
                paths.add(path); hashes.add(entry.get("hash"))
            except (ValueError, KeyError, TypeError) as exc: reasons.append(str(exc))
        groups[group] = (paths, hashes)
    if not case.get("candidate_files"): reasons.append("missing initial inputs")
    if not case.get("evaluation_files"): reasons.append("missing separate acceptance material")
    if groups["candidate_files"][0] & groups["evaluation_files"][0] or groups["candidate_files"][1] & groups["evaluation_files"][1]:
        reasons.append("solution/acceptance leakage into candidate inputs")
    acceptance = case.get("acceptance", {})
    if not isinstance(acceptance, dict) or not acceptance.get("procedure") or acceptance.get("reproducible") is not True:
        reasons.append("no reproducible acceptance (valid work may still be ineligible)")
    for service in case.get("environment", {}).get("services", []):
        if service.get("available") is not True or service.get("permission") is not True:
            reasons.append("unavailable service or permission: " + service.get("name", "unknown"))
    base = case.get("base_commit")
    if base and not re.fullmatch(r"[0-9a-f]{40,64}", base):
        reasons.append("invalid base commit identity")
        base = None
    if base and case.get("type") == "distilled":
        repository = repo or next((p for p in root.resolve().parents if (p / ".git").exists()), None)
        if repository is None or subprocess.run(["git", "-C", str(repository), "cat-file", "-e", base + "^{commit}"], capture_output=True).returncode:
            reasons.append("unavailable base commit")
    if case.get("type") == "faithful":
        if not base: reasons.append("missing base commit")
        elif repo is None: reasons.append("base repository unavailable")
        elif subprocess.run(["git", "-C", str(repo), "cat-file", "-e", base + "^{commit}"], capture_output=True).returncode:
            reasons.append("unavailable base commit")
        if case.get("dirty_inputs_required") and not case.get("dirty_inputs_preserved"):
            reasons.append("dirty starting inputs not preserved")
    return {"id": case.get("id"), "eligible": not reasons, "reasons": reasons, "held_out": case.get("held_out") is True}

def validate_suite(path, repo=None):
    suite = json.loads(path.read_text())
    if suite.get("schema") != "tusker.work-benchmark-suite/v1": raise ValueError("unsupported suite schema")
    results = []; ids = set()
    for entry in suite.get("cases", []):
        case_path = safe(path.parent, entry["path"])
        if digest(case_path) != entry.get("hash"): raise ValueError("changed frozen case: " + entry["path"])
        case = json.loads(case_path.read_text())
        if case.get("id") in ids: raise ValueError("duplicate case ID")
        ids.add(case.get("id")); results.append(validate_case(case, case_path.parent, repo))
    if any(x["eligible"] for x in results) and not any(x["eligible"] and x["held_out"] for x in results):
        raise ValueError("eligible suite needs held-out validation")
    if not suite.get("exclusions"): raise ValueError("explicit exclusions ledger required")
    return {"eligible_count": sum(x["eligible"] for x in results), "cases": results, "exclusions": suite["exclusions"], "coverage": "real evidence only; no synthetic padding"}

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--suite", type=Path, required=True); parser.add_argument("--repo", type=Path)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    try:
        result = validate_suite(args.suite, args.repo)
        print(json.dumps(result, indent=2))
        return int(any(not x["eligible"] for x in result["cases"]))
    except (ValueError, OSError, KeyError, TypeError) as exc:
        parser.exit(1, str(exc) + "\n")
if __name__ == "__main__": raise SystemExit(main())
