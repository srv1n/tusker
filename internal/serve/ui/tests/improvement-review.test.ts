import { expect, test } from "bun:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { ImprovementEvidence, improvementEvidenceError, improvementState, reviewImprovementBatch } from "../src/features/ops/ImprovementReview";
import type { FeedbackDoc, FeedbackImprovement } from "../src/types/domain";

function proposal(id = "IMP-one"): FeedbackImprovement {
 return { schema: "tusker.feedback-improvement/v1", id, projectKey: "/project", groupKey: id, revision: "rev-current", topic: "Repeated checks", problem: "Repeated suite", examples: ["Task checked twice"], uncertainties: "May be deliberate", expectedImpact: "Less repeated work", smallestChange: "Reuse receipt", scope: "Same inputs", qualityGuardrail: "Changed inputs rerun", measurementPlan: "Observe fresh work", sources: [{ kind: "note", ref: "feedback/agents/source.md" }, { kind: "note", ref: "feedback/agents/deleted.md", missing: true }], review: { decision: "accepted", actor: "human:owner", time: "now", reason: "Bounded" }, measurement: { outcome: "not_measured" }, createdBy: "agent:test", createdAt: "now" };
}
test("WMI improvement acceptance stays unapplied and unmeasured", () => {
 expect(improvementState(proposal())).toBe("accepted · unapplied · not_measured");
 const p = proposal(); p.application = { reference: "commit:abc", actor: "human:owner", time: "now" };
 expect(improvementState(p)).toBe("accepted · applied: commit:abc · not_measured");
});
test("WMI improvement measured outcomes require report, rubric and cohort", () => {
 for (const outcome of ["improved", "regressed", "inconclusive"] as const) {
  const p = proposal(); p.measurement = { outcome, rubric: "rubric", cohort: "fresh" };
  expect(improvementEvidenceError(p)).toContain("report");
  p.measurement.report = "comparison.json";
  expect(improvementEvidenceError(p)).toBeUndefined();
  expect(improvementState(p)).toContain(outcome);
 }
});
test("WMI improvement batch preserves successful and stale outcomes independently", async () => {
 const items = [proposal("first"), proposal("stale"), proposal("last")];
 const writes: FeedbackImprovement[] = [];
 const outcomes = await reviewImprovementBatch(items, "deferred", "Needs a wider cohort", async (p) => {
  if (p.id === "stale") throw new Error("stale improvement revision; reload");
  writes.push(p);
 });
 expect(outcomes).toEqual({ first: "Saved", stale: "stale improvement revision; reload", last: "Saved" });
 expect(writes.map((p) => p.id)).toEqual(["first", "last"]);
 expect(writes.every((p) => p.revision === "rev-current" && !p.application && p.measurement.outcome === "not_measured")).toBe(true);
 expect(items[0]!.review.decision).toBe("accepted");
});
test("WMI improvement source drill-down retains missing citations and actual examples", () => {
 const note = { relativePath: "feedback/agents/source.md", friction: "Real source friction", productIdea: "Real source change" } as FeedbackDoc;
 const html = renderToStaticMarkup(createElement(ImprovementEvidence, { proposal: proposal(), feedback: [note] }));
 expect(html).toContain("Real source friction"); expect(html).toContain("Real source change");
 expect(html).toContain("feedback/agents/deleted.md"); expect(html).toContain("missing/deleted source");
 expect(html).toContain("No measurement report"); expect(html).toContain("Changed inputs rerun");
});
