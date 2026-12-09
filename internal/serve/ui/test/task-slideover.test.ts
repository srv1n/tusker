import { expect, test } from "bun:test";
import { neighbourTask } from "../src/features/workbench/inspector/taskPanel";
import type { NowNeed, NowTask } from "../src/features/now/types";

/*
  The ticket slide-over, driven like a person would: whole-row clicks, Enter on
  a focused row, j/k and arrows while it is open, Esc and a click outside, and
  the ?task= URL through reload and back. jsdom stands in for the browser.
*/

test("row navigation walks the rows on screen and starts at the edge", () => {
  const ids = ["A-T-1", "A-T-2", "A-T-3"];
  expect(neighbourTask(ids, "A-T-1", 1)).toBe("A-T-2");
  expect(neighbourTask(ids, "A-T-2", -1)).toBe("A-T-1");
  expect(neighbourTask(ids, "A-T-3", 1)).toBeUndefined();
  expect(neighbourTask(ids, "Z-T-9", 1)).toBe("A-T-1");
  expect(neighbourTask(ids, "Z-T-9", -1)).toBe("A-T-3");
});

const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString();

test("a row opens its ticket in the slide-over; keys move it; Esc, outside clicks and back close it", async () => {
  const { JSDOM } = await import("jsdom");
  const dom = new JSDOM('<!doctype html><html><body><main id="root"></main></body></html>', { url: "http://localhost/", pretendToBeVisual: true });
  const win = dom.window as unknown as Record<string, any>;
  win.scrollTo = () => {};
  const g = globalThis as Record<string, unknown>;
  const saved = new Map<string, unknown>();
  const install = (key: string, value: unknown) => {
    saved.set(key, g[key]);
    g[key] = value;
  };
  for (const key of ["window", "document", "navigator", "HTMLElement", "HTMLInputElement", "HTMLTextAreaElement", "HTMLSelectElement", "HTMLButtonElement", "Element", "Node", "Event", "CustomEvent", "KeyboardEvent", "MouseEvent", "FocusEvent", "DocumentFragment", "MutationObserver", "localStorage", "sessionStorage", "location", "history"]) install(key, win[key]);
  for (const key of ["getComputedStyle", "requestAnimationFrame", "cancelAnimationFrame", "scrollTo"]) install(key, typeof win[key] === "function" ? win[key].bind(win) : win[key]);
  install("IS_REACT_ACT_ENVIRONMENT", true);
  install("fetch", async (input: string) => {
    const match = /\/api\/tasks\/([^?]+)/.exec(String(input));
    if (!match) return new Response(null, { status: 404 });
    const { readyTask } = await import("../previews/wux/inspector/fixtures");
    const { sampleState } = await import("../src/features/workbench/overview/previewFixtures");
    const id = decodeURIComponent(match[1]!);
    return new Response(JSON.stringify({ ...readyTask, id, title: `Ticket ${id}`, projectId: "demo", state: sampleState("planned") }), { headers: { "content-type": "application/json" } });
  });
  try {
    const React = await import("react");
    const { act, createElement } = React;
    const { createRoot } = await import("react-dom/client");
    const { QueryClient, QueryClientProvider } = await import("@tanstack/react-query");
    const { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider, Outlet } = await import("@tanstack/react-router");
    const { ConfirmProvider } = await import("../src/components/ui/action-feedback");
    const { InFlightList, NeedsYouList, UrlTabs } = await import("../src/features/now/NowSections");
    const { TaskSlideOver } = await import("../src/features/workbench/inspector/taskPanel");

    const inFlight = [
      { id: "DPR-T-0014", title: "India Legal", state: "running", layer: 0, source: "commit", detail: "dpr-0014c", since: minutesAgo(24) },
      { id: "DPR-T-0015", title: "Search desk", state: "running", layer: 0, source: "claim", actor: "agent:x", since: minutesAgo(40) },
    ] as NowTask[];
    const needs: NowNeed[] = [
      { id: "g1", kind: "gate", category: "action", taskId: "SHR-T-0021", gateId: "SHR-G-0001", title: "Share", need: "Give access: pick a hostname" },
      { id: "g2", kind: "gate", category: "action", taskId: "SHR-T-0021", gateId: "SHR-G-0002", title: "Share", need: "Pay: India Legal embeddings" },
    ];
    const screen = () => createElement("div", null,
      createElement(UrlTabs, { label: "Now", current: "inflight", tabs: [{ key: "inflight", label: "In flight", count: 2 }, { key: "landed", label: "Landed today", count: 0 }] }),
      createElement(InFlightList, { projectId: "demo", tasks: inFlight, activeHours: 12 }),
      createElement(NeedsYouList, { needs }),
      createElement("p", { id: "outside" }, "elsewhere"),
      createElement(TaskSlideOver, { context: (id: string) => id === "DPR-T-0014" ? "In flight: commit on dpr-0014c" : null }),
    );
    const rootRoute = createRootRoute({ component: () => createElement(Outlet) });
    const projectRoute = createRoute({
      getParentRoute: () => rootRoute,
      path: "p/$projectId",
      validateSearch: (search: Record<string, unknown>): { task?: string; tab?: string } => ({ task: typeof search.task === "string" ? search.task : undefined, tab: typeof search.tab === "string" ? search.tab : undefined }),
      component: screen,
    });
    const history = createMemoryHistory({ initialEntries: ["/p/demo?task=DPR-T-0015"] });
    const router = createRouter({ routeTree: rootRoute.addChildren([projectRoute]), history });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const doc = win.document as Document;
    let root: { unmount: () => void } | undefined;
    const settle = async () => {
      for (let i = 0; i < 5; i++) await act(async () => { await new Promise((resolve) => setTimeout(resolve, 5)); });
    };
    await act(async () => {
      await router.load();
      root = createRoot(doc.getElementById("root")!);
      root.render(createElement(QueryClientProvider, { client }, createElement(ConfirmProvider, null, createElement(RouterProvider, { router }))));
    });
    await settle();
    const openTask = () => (router.state.location.search as { task?: string }).task;
    const panel = () => doc.querySelector('[role="dialog"]');
    const row = (id: string) => doc.querySelector<HTMLElement>(`[data-task-row="${id}"]`)!;
    const key = async (k: string, target: EventTarget = doc.body) => {
      await act(async () => { target.dispatchEvent(new win.KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true })); });
      await settle();
    };
    const click = async (el: Element) => {
      await act(async () => {
        el.dispatchEvent(new win.MouseEvent("mousedown", { bubbles: true }));
        el.dispatchEvent(new win.MouseEvent("click", { bubbles: true }));
      });
      await settle();
    };

    // Reload: a ?task= URL opens the ticket straight away, with the full panel.
    expect(openTask()).toBe("DPR-T-0015");
    expect(panel()?.getAttribute("aria-label")).toContain("DPR-T-0015");
    expect(doc.querySelector('[data-testid="inspector-open-task"]')?.textContent).toBe("Open full page");
    expect(doc.querySelector('[data-testid="inspector-acceptance"]')).not.toBeNull();
    expect(doc.querySelector('[data-testid="inspector-verification"]')).not.toBeNull();
    expect(doc.querySelector('[data-testid="inspector-intent"]')).not.toBeNull();

    // Esc closes it and drops ?task= from the URL.
    await key("Escape");
    expect(openTask()).toBeUndefined();
    expect(panel()).toBeNull();

    // A click anywhere on the row, here its title, opens it, with the screen's reason.
    const title = Array.from(row("DPR-T-0014").querySelectorAll("span")).find((span) => span.textContent === "India Legal")!;
    await click(title);
    expect(openTask()).toBe("DPR-T-0014");
    expect(panel()?.getAttribute("aria-label")).toContain("DPR-T-0014");
    expect(doc.querySelector('[data-testid="inspector-context"]')?.textContent).toContain("commit on dpr-0014c");
    expect(row("DPR-T-0014").getAttribute("data-selected")).toBe("true");

    // j and ArrowDown move to the next row, k and ArrowUp back, while it stays open.
    await key("j");
    expect(openTask()).toBe("DPR-T-0015");
    await key("ArrowDown");
    expect(openTask()).toBe("SHR-T-0021");
    await key("k");
    expect(openTask()).toBe("DPR-T-0015");
    await key("ArrowUp");
    expect(openTask()).toBe("DPR-T-0014");
    expect(panel()?.getAttribute("aria-label")).toContain("DPR-T-0014");

    // A click outside the panel and the rows closes it.
    await click(doc.getElementById("outside")!);
    expect(openTask()).toBeUndefined();
    expect(panel()).toBeNull();

    // A nested gate line opens the task it belongs to; one row holds both gates.
    expect(doc.querySelectorAll('[data-task-row="SHR-T-0021"]').length).toBe(1);
    const gateLine = doc.querySelector('[data-now-need-line="SHR-G-0002"]')!;
    await click(gateLine);
    expect(openTask()).toBe("SHR-T-0021");

    // Back returns to the closed state; forward reopens it.
    await act(async () => { router.history.back(); });
    await settle();
    expect(openTask()).toBeUndefined();
    await act(async () => { router.history.forward(); });
    await settle();
    expect(openTask()).toBe("SHR-T-0021");
    await key("Escape");

    // Enter on a focused row opens it, like a click.
    const focused = row("DPR-T-0015");
    expect(focused.getAttribute("tabindex")).toBe("0");
    focused.focus();
    await key("Enter", focused);
    expect(openTask()).toBe("DPR-T-0015");

    // Keys typed into a field never move the panel.
    const input = doc.createElement("input");
    doc.body.appendChild(input);
    await key("j", input);
    expect(openTask()).toBe("DPR-T-0015");

    // The tab choice lives in the URL next to the open ticket.
    await click(doc.querySelector('[data-tab="landed"]')!);
    expect(router.state.location.search).toMatchObject({ tab: "landed" });
    expect(router.state.location.href).toContain("tab=landed");

    await act(async () => root!.unmount());
  } finally {
    for (const [key, value] of saved) g[key] = value;
    dom.window.close();
  }
}, 60_000);
