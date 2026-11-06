import { expect, test } from "bun:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient } from "@tanstack/react-query";
import { evidenceHref, measurementMatches, metricLabel, WorkEvidenceSummary } from "../src/features/runs/WorkEvidence";
import { qk } from "../src/lib/queries";
import { invalidateStreamEvent } from "../src/lib/stream";
import type { WorkMeasurementSummary } from "../src/types/domain";
const missing = { value: null, availability: "missing", reason: "not captured", sources: [] };
const data: WorkMeasurementSummary = {
 measurement: { schema: "tusker.work-measurement/v1", collector_version: "1", captured_at: "2026-11-06T00:00:00Z", project_id: "one", complete: false, diagnostics: ["attempt_bound_reached"], tasks: [{task_id:"APP-T-0001",state:"ready",attempts:[],diagnostics:[],sources:[]}] },
 metrics: { tokens: missing, human_turns: missing, calendar_seconds: missing, active_seconds: missing, waiting_seconds: missing, api_equivalent_usd: missing },
 offset: 0, limit: 25, collectedAttempts: 0, evidence: [{id:"old",label:"Pruned diff",kind:"diff",ref:"/private/source.diff",href:"/p/one/docs/source.diff",availability:"expired",kept:false}], corrections:[{id:"correction",date:"2026-11-06",actor:"human:owner",slug:"fix",relativePath:"feedback/fix.md",context:"APP-T-0001",friction:"Later correction",productIdea:"",impact:"",related:["APP-T-0001"],fields:{}}],verification:[]
};
test("unknown usage stays unknown and pruned artifacts have no download link", () => {
 const html = renderToStaticMarkup(createElement(WorkEvidenceSummary,{data}));
 expect(html).toContain("unknown · missing"); expect(html).toContain("Incomplete coverage"); expect(html).toContain("No managed attempts observed"); expect(html).toContain("expired"); expect(html).not.toContain('href="/p/one/docs/source.diff"');
 expect(html).toContain("human:owner");expect(html).toContain("Later correction");expect(html).toContain("do not edit the transcript");
 expect(metricLabel({...missing,value:0,availability:"available"})).toStartWith("0 · available");
});
test("navigation cannot reuse another task or project's late response", () => {
 expect(measurementMatches(data,"two","APP-T-0001")).toBe(false);expect(measurementMatches(data,"one","APP-T-0002")).toBe(false);
 const qc = new QueryClient();qc.setQueryData(qk.workMeasurement("APP-T-0001","one"),data);
 expect(qc.getQueryData(qk.workMeasurement("APP-T-0001","two"))).toBeUndefined();expect(qc.getQueryData(qk.workMeasurement("APP-T-0002","one"))).toBeUndefined();
});
test("run, task, evidence and correction events invalidate only the selected project evidence", () => {
 for (const key of ["runs:APP-T-0001","tasks:APP-T-0001","evidence","feedback","attempts:APP-T-0001"]) {
 const qc = new QueryClient();const a=qk.workMeasurement("APP-T-0001","one"),b=qk.workMeasurement("APP-T-0001","two");qc.setQueryData(a,data);qc.setQueryData(b,data);
 invalidateStreamEvent(qc,{kind:"changed",keys:[key],project:"one"});expect(qc.getQueryState(a)?.isInvalidated).toBe(true);expect(qc.getQueryState(b)?.isInvalidated).toBe(false);
 }
});
test("raw paths and unsafe external hrefs are never promoted to downloads", () => {
 const card=data.evidence[0]!;expect(evidenceHref({...card,availability:"available",href:"file:///private/file"})).toBeUndefined();expect(evidenceHref({...card,availability:"available",href:"javascript:alert(1)"})).toBeUndefined();
});
