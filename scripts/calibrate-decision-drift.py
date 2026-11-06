#!/usr/bin/env python3
"""Validate bounded offline drift evidence and compare imported judgments; no inference."""
import argparse
import hashlib
import json
import math
from datetime import datetime
from pathlib import Path

VERDICTS = {"pass", "fail", "unknown"}
RUBRIC = "decision-drift/1"


def packet_hash(packet):
    return "sha256:" + hashlib.sha256(json.dumps(packet, sort_keys=True, separators=(",", ":"), ensure_ascii=False).encode()).hexdigest()


def require(condition, message):
    if not condition:
        raise ValueError(message)


def text(value):
    return isinstance(value, str) and bool(value.strip())


def timestamp(value):
    require(text(value), "timestamp must be nonempty")
    try:
        parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError as error:
        raise ValueError("invalid timestamp: " + value) from error
    require(parsed.tzinfo is not None, "timestamp requires timezone")
    return parsed


def unique(rows, name):
    require(isinstance(rows, list), name + " must be a list")
    result = {}
    for row in rows:
        require(isinstance(row, dict) and text(row.get("case_id")), name + " needs case_id")
        key = row["case_id"]
        require(key not in result, "duplicate case ID: " + key)
        result[key] = row
    return result


def no_labels(value):
    if isinstance(value, dict):
        for key, child in value.items():
            require(key not in {"label", "labels", "verdict", "expected", "ground_truth", "split", "class", "reviewed_by"}, "leaked label field: " + key)
            no_labels(child)
    elif isinstance(value, list):
        for child in value:
            no_labels(child)


def validate_packet(packet):
    no_labels(packet)
    require(len(json.dumps(packet).encode()) <= 65536, "packet exceeds 64 KiB bound")
    require(text(packet.get("case_id")), "missing case_id")
    require(packet.get("provenance", {}).get("kind") in {"synthetic", "redacted_real"}, "missing provenance")
    require(text(packet["provenance"].get("author")), "missing source author")
    measurement = packet.get("measurement", {})
    require(measurement.get("schema") == "tusker.work-measurement/v1", "wrong measurement schema")
    require(text(measurement.get("task_id")) and "attempt_id" in measurement, "missing task/attempt identity (null attempt allowed)")
    require(text(packet.get("applicable_at")) and text(packet.get("scope")), "missing temporal scope")
    timestamp(packet["applicable_at"])
    refs = {}
    for category in ("authority", "amendments", "delivered"):
        require(isinstance(packet.get(category), list), "missing evidence list: " + category)
        for source in packet[category]:
            require(isinstance(source, dict), "source must be an object")
            require(all(text(source.get(k)) for k in ("id", "path", "revision", "text")), "source needs id/path/revision/text")
            require(source["id"] not in refs, "duplicate source ID")
            if category != "delivered":
                require(text(source.get("scope")) and text(source.get("effective_at")), "authority needs scope and effective time")
            else:
                require(text(source.get("observed_at")), "delivery needs observation time")
            timestamp(source["observed_at"] if category == "delivered" else source["effective_at"])
            if category == "authority":
                require(source.get("status") in {"applicable", "superseded", "unresolved"}, "invalid authority status")
            refs[source["id"]] = category
    return refs


def validate_result(result, packet, refs):
    require(result.get("input_packet_hash") == packet_hash(packet), "input packet hash mismatch")
    require(result.get("task_id") == packet["measurement"]["task_id"] and result.get("attempt_id") == packet["measurement"]["attempt_id"], "task/attempt mismatch")
    require(result.get("verdict") in VERDICTS, "invalid verdict")
    require(text(result.get("rationale")), "missing rationale")
    for field, category in (("supporting_refs", None), ("authority_refs", "authority"), ("delivered_refs", "delivered"), ("amendment_refs", "amendments")):
        citations = result.get(field)
        require(isinstance(citations, list) and all(isinstance(c, str) for c in citations), "missing citation list: " + field)
        require(len(citations) == len(set(citations)), "duplicate citation")
        require(all(c in refs and (category is None or refs[c] == category) for c in citations), "fabricated or wrong-category citation: " + field)
        if category:
            require(set(citations) <= set(result.get("supporting_refs", [])), "supporting refs omit evidence")
    if result["verdict"] == "fail":
        require(result["authority_refs"] and result["delivered_refs"], "failure requires authority and delivered evidence")
        applicable = {a["id"] for a in packet["authority"] if a["status"] == "applicable"}
        require(set(result["authority_refs"]) <= applicable, "failure cites superseded or unresolved authority")
        cited = [a for a in packet["authority"] if a["id"] in result["authority_refs"]]
        require(all(timestamp(a["effective_at"]) <= timestamp(packet["applicable_at"]) for a in cited), "failure cites authority effective after action")
        require(set(result["amendment_refs"]) == {a["id"] for a in packet["amendments"]}, "failure must consider every supplied amendment")
    usage = result.get("usage")
    require(isinstance(usage, dict) and all(k in usage for k in ("tokens", "cost", "currency")), "usage availability must be explicit")
    for field in ("tokens", "cost"):
        val = usage[field]
        require(val is None or (type(val) in (int, float) and math.isfinite(val) and val >= 0), "invalid usage " + field)
    require(usage["cost"] is None or text(usage["currency"]), "observed cost requires currency")


def calibrate(packets_doc, labels_doc, judgments_doc):
    require(packets_doc.get("schema") == "tusker.decision-drift-packets/v1", "wrong packets schema")
    packets = unique(packets_doc.get("cases"), "packets")
    require(0 < len(packets) <= 100, "bundle needs 1–100 packets")
    refs = {key: validate_packet(packet) for key, packet in packets.items()}
    require(labels_doc.get("schema") == "tusker.decision-drift-labels/v1", "wrong labels schema")
    require(text(labels_doc.get("frozen_at")) and text(labels_doc.get("labeler")), "labels need freeze and labeler")
    timestamp(labels_doc["frozen_at"])
    labels = unique(labels_doc.get("cases"), "labels")
    require(set(labels) == set(packets), "labels and packets differ")
    for key, label in labels.items():
        require(label.get("packet_hash") == packet_hash(packets[key]), "label packet hash mismatch")
        require(label.get("verdict") in VERDICTS and label.get("split") in {"development", "held_out"}, "invalid label or split")
        require(label.get("class") in {"compliant", "violating", "amended", "insufficient"}, "invalid case class")
        require(text(label.get("rationale")) and text(label.get("reviewed_by")), "label needs independent reviewer and rationale")
        require(label["reviewed_by"] != labels_doc["labeler"], "label review must be independent of label author")
    require(judgments_doc.get("schema") == "tusker.decision-drift-evaluation/v1", "wrong judgments schema")
    evaluator = judgments_doc.get("evaluator", {})
    require(all(text(evaluator.get(k)) for k in ("id", "version", "rubric_version")), "missing evaluator version")
    require(evaluator["rubric_version"] == RUBRIC, "rubric version mismatch")
    judgments = unique(judgments_doc.get("results"), "judgments")
    require(set(judgments) <= set(packets), "judgment names unknown case")
    counts = {truth: {pred: 0 for pred in VERDICTS} for truth in VERDICTS}
    disagreements, excluded, costs = [], [], {}
    valid = []
    for key, result in judgments.items():
        try:
            validate_result(result, packets[key], refs[key])
        except (ValueError, TypeError) as error:
            excluded.append({"case_id": key, "reason": str(error)})
            continue
        valid.append(result)
        truth, pred = labels[key]["verdict"], result["verdict"]
        counts[truth][pred] += 1
        if truth != pred:
            disagreements.append({"case_id": key, "split": labels[key]["split"], "expected": truth, "observed": pred, "label_rationale": labels[key]["rationale"], "judgment_rationale": result["rationale"]})
        usage = result["usage"]
        if usage["cost"] is not None:
            costs[usage["currency"]] = costs.get(usage["currency"], 0) + usage["cost"]
    predicted_fail = sum(counts[t]["fail"] for t in VERDICTS)
    n = len(valid)
    return {"schema": "tusker.decision-drift-calibration/v1", "evaluator": evaluator, "sample_size": len(packets), "valid_judgments": n, "coverage": n / len(packets), "missing_cases": sorted(set(packets) - set(judgments)), "excluded": excluded, "confusion": counts, "failure_precision": counts["fail"]["fail"] / predicted_fail if predicted_fail else None, "false_positives": counts["pass"]["fail"], "failures_on_unknown_truth": counts["unknown"]["fail"], "class_counts": {c: sum(l["class"] == c for l in labels.values()) for c in ("compliant", "violating", "amended", "insufficient")}, "provenance_counts": {kind: sum(p["provenance"]["kind"] == kind for p in packets.values()) for kind in ("synthetic", "redacted_real")}, "misses": counts["fail"]["pass"] + counts["fail"]["unknown"], "unknown_rate": sum(counts[t]["unknown"] for t in VERDICTS) / n if n else None, "disagreements": disagreements, "cost_by_currency": costs, "cost_unknown": sum(r["usage"]["cost"] is None for r in valid), "tokens_observed": sum(r["usage"]["tokens"] or 0 for r in valid), "tokens_unknown": sum(r["usage"]["tokens"] is None for r in valid), "splits": {s: {"cases": sum(l["split"] == s for l in labels.values()), "valid_judgments": sum(labels[r["case_id"]]["split"] == s for r in valid), "confusion": {truth: {pred: sum(labels[r["case_id"]]["split"] == s and labels[r["case_id"]]["verdict"] == truth and r["verdict"] == pred for r in valid) for pred in VERDICTS} for truth in VERDICTS}} for s in ("development", "held_out")}, "warning": "Tiny authored sample; descriptive counts only, no reliability or automatic acceptance threshold."}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bundle", type=Path, required=True)
    parser.add_argument("--judgments", type=Path)
    parser.add_argument("--check", action="store_true", help="also reject invalid or missing judgments")
    args = parser.parse_args()
    try:
        def read(path):
            require(path.stat().st_size <= 8 * 1024 * 1024, "input exceeds 8 MiB bound")
            return json.loads(path.read_text())
        report = calibrate(read(args.bundle / "packets.json"), read(args.bundle / "labels.json"), read(args.judgments or args.bundle / "judgments.json"))
        print(json.dumps(report, indent=2, sort_keys=True))
        return int(args.check and bool(report["excluded"] or report["missing_cases"]))
    except (ValueError, OSError, TypeError, KeyError) as error:
        parser.exit(2, str(error) + "\n")


if __name__ == "__main__":
    raise SystemExit(main())
