import { expect, test } from "bun:test";
import { GRAPH_MAX_OPEN, graphReadable, layoutGraph, shortIds } from "../src/features/now/nowGraph";
import type { NowTask } from "../src/features/now/types";

const task = (id: string, state: NowTask["state"], layer: number, dependsOn: string[] = []): NowTask => ({ id, title: id, state, layer, dependsOn });

test("layers left to right, edges only between open tasks, independent tasks set apart", () => {
  const tasks = [
    task("X-T-0001", "done", -1),
    task("X-T-0002", "running", 0),
    task("X-T-0003", "blocked", 1, ["X-T-0002"]),
    task("X-T-0004", "blocked", 2, ["X-T-0003"]),
    task("X-T-0005", "ready", 0),
  ];
  const layout = layoutGraph(tasks);
  expect(layout.nodes.map((n) => n.task.id)).toEqual(["X-T-0002", "X-T-0003", "X-T-0004"]);
  const xs = Object.fromEntries(layout.nodes.map((n) => [n.task.id, n.x]));
  expect(xs["X-T-0002"]).toBeLessThan(xs["X-T-0003"]);
  expect(xs["X-T-0003"]).toBeLessThan(xs["X-T-0004"]);
  expect(layout.edges.map((e) => `${e.from}>${e.to}`)).toEqual(["X-T-0002>X-T-0003", "X-T-0003>X-T-0004"]);
  expect(layout.loose.map((t) => t.id)).toEqual(["X-T-0005"]);
});

test("the graph is skipped without edges or above the open-task cap", () => {
  expect(graphReadable([task("A-T-0001", "ready", 0), task("A-T-0002", "ready", 0)])).toBe(false);
  const many = Array.from({ length: GRAPH_MAX_OPEN + 1 }, (_, i) => task(`A-T-${String(i).padStart(4, "0")}`, "blocked", 1, ["A-T-9999"]));
  expect(graphReadable(many)).toBe(false);
  expect(graphReadable([task("A-T-0001", "ready", 0), task("A-T-0002", "blocked", 1, ["A-T-0001"])])).toBe(true);
});

test("short ids drop a shared epic prefix only", () => {
  expect(shortIds(["DPR-T-0001", "DPR-T-0002"])("DPR-T-0001")).toBe("T-0001");
  expect(shortIds(["DPR-T-0001", "SRC-T-0002"])("DPR-T-0001")).toBe("DPR-T-0001");
});
