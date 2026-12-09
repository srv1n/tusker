import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { createElement, type ReactNode } from "react";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { evidenceText, groupNeeds, InFlightList, NeedsYouList } from "../src/features/now/NowSections";
import type { NowNeed, NowTask } from "../src/features/now/types";

const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString();

test("in-flight evidence reads as one plain reason with a live age", () => {
  expect(evidenceText({ source: "commit", detail: "dpr-0014c", since: minutesAgo(24) })).toBe("commit 24m ago on dpr-0014c");
  expect(evidenceText({ source: "worktree", detail: "backend-dpr-0014c", since: minutesAgo(120) })).toBe("worktree backend-dpr-0014c, touched 2h ago");
  expect(evidenceText({ source: "claim", actor: "agent:x", since: minutesAgo(120) })).toBe("claimed by agent:x 2h ago");
  expect(evidenceText({ source: "edit", detail: "uncommitted", since: minutesAgo(40) })).toBe("task file edited 40m ago, uncommitted");
  expect(evidenceText({ source: "edit", actor: "human:sarav", detail: "human:sarav", since: minutesAgo(40) })).toBe("task edited by human:sarav 40m ago");
});

async function render(node: ReactNode): Promise<string> {
  const rootRoute = createRootRoute({ component: () => node });
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ["/"] }) });
  await router.load();
  return renderToStaticMarkup(createElement(RouterProvider, { router }));
}

test("the in-flight list says nothing is in flight only when it is empty", async () => {
  const task = { id: "DPR-T-0014", title: "India Legal", state: "running", layer: 0, source: "commit", detail: "dpr-0014c", since: minutesAgo(24), epic: "DPR" } as NowTask;
  const busy = await render(createElement(InFlightList, { projectId: "p", tasks: [task], activeHours: 12 }));
  expect(busy).toContain("DPR-T-0014");
  expect(busy).toContain("commit 24m ago on dpr-0014c");
  expect(busy).not.toContain("Nothing in flight");
  expect(await render(createElement(InFlightList, { projectId: "p", tasks: [], activeHours: 12 }))).toContain("Nothing in flight");
});

test("every need says what it needs in plain words", async () => {
  const needs: NowNeed[] = [
    { id: "g", kind: "gate", taskId: "SRC-T-0016", title: "Proxy profiles", need: "Give access: buy the smallest plan" },
    { id: "r", kind: "review", taskId: "DPR-T-0009", title: "Desk", need: "3 of 3 acceptance rows have no passing proof: check them, then accept or send it back" },
  ];
  const html = await render(createElement(NeedsYouList, { projectId: "p", needs }));
  expect(html).toContain("Your action");
  expect(html).toContain("Give access: buy the smallest plan");
  expect(html).toContain("Review");
  expect(html).toContain("check them, then accept or send it back");
});

test("gates on one task group into one row, and dormant reviews and escalations fold away uncounted", async () => {
  const needs: NowNeed[] = [
    { id: "g1", kind: "gate", category: "action", taskId: "SHR-T-0021", gateId: "SHR-G-0001", title: "Share", need: "Give access: pick a hostname" },
    { id: "g2", kind: "gate", category: "action", taskId: "SHR-T-0021", gateId: "SHR-G-0002", title: "Share", need: "Pay: embeddings" },
    { id: "g3", kind: "gate", category: "action", taskId: "SHR-T-0021", gateId: "SHR-G-0003", title: "Share", need: "Do by hand: publish terms" },
    { id: "r1", kind: "review", category: "review", taskId: "DPR-T-0009", title: "Desk", need: "Check the proof", dormant: true },
    { id: "e1", kind: "escalation", category: "escalation", taskId: "DPR-T-0003", title: "ESC-0001 · P1 escalation", need: "Look into it", dormant: true },
  ];
  const groups = groupNeeds(needs);
  expect(groups.map((group) => [group.taskId, group.needs.length, group.dormant])).toEqual([["SHR-T-0021", 3, false], ["DPR-T-0009", 1, true], ["DPR-T-0003", 1, true]]);
  const html = await render(createElement(NeedsYouList, { needs }));
  expect(html.match(/data-task-row="SHR-T-0021"/g)?.length).toBe(1);
  expect(html).toContain('data-now-need-line="SHR-G-0003"');
  expect(html).toContain("3 gates");
  expect(html).toContain("2 dormant");
  expect(html).not.toContain("Check the proof");
  expect(html).toMatch(/Needs you<span[^>]*>1</);
});
