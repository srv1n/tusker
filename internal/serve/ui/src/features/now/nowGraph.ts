import type { NowTask } from "./types";

/*
  Layered left-to-right layout for the open tasks of one epic or wave. The
  server already gives every open task its column (`layer`: the longest chain of
  open dependencies below it), so this only stacks each column and routes the
  edges. Tasks that no open task depends on and that depend on no open task
  would only add a tall empty column, so they are returned apart as `loose` and
  drawn as a strip of chips.
*/

export const GRAPH_MAX_OPEN = 40;
export const NODE_W = 62;
export const NODE_H = 22;
export const COL_GAP = 46;
export const ROW_GAP = 8;
export const PAD = 6;

export interface GraphNode {
  task: NowTask;
  x: number;
  y: number;
}

export interface GraphEdge {
  from: string;
  to: string;
  path: string;
}

export interface GraphLayout {
  nodes: GraphNode[];
  edges: GraphEdge[];
  loose: NowTask[];
  width: number;
  height: number;
}

export function isOpen(task: NowTask): boolean {
  return task.state !== "done" && task.state !== "cancelled";
}

/** Whether the graph is worth drawing: some edge, and few enough open tasks to read. */
export function graphReadable(tasks: NowTask[]): boolean {
  const open = tasks.filter(isOpen);
  return open.length <= GRAPH_MAX_OPEN && open.some((task) => (task.dependsOn?.length ?? 0) > 0);
}

export function layoutGraph(tasks: NowTask[]): GraphLayout {
  const open = tasks.filter(isOpen);
  const ids = new Set(open.map((task) => task.id));
  const linked = new Set<string>();
  for (const task of open) {
    for (const dep of task.dependsOn ?? []) {
      if (ids.has(dep)) {
        linked.add(task.id);
        linked.add(dep);
      }
    }
  }
  const loose = open.filter((task) => !linked.has(task.id));
  const connected = open.filter((task) => linked.has(task.id));
  const columns = new Map<number, NowTask[]>();
  for (const task of connected) {
    const column = columns.get(task.layer) ?? [];
    column.push(task);
    columns.set(task.layer, column);
  }
  const position = new Map<string, GraphNode>();
  let height = PAD * 2;
  const keys = [...columns.keys()].sort((a, b) => a - b);
  keys.forEach((key, index) => {
    const column = (columns.get(key) ?? []).sort((a, b) => a.id.localeCompare(b.id));
    column.forEach((task, row) => {
      position.set(task.id, { task, x: PAD + index * (NODE_W + COL_GAP), y: PAD + row * (NODE_H + ROW_GAP) });
    });
    height = Math.max(height, PAD * 2 + column.length * NODE_H + Math.max(0, column.length - 1) * ROW_GAP);
  });
  const edges: GraphEdge[] = [];
  for (const task of connected) {
    const to = position.get(task.id);
    for (const dep of task.dependsOn ?? []) {
      const from = position.get(dep);
      if (!from || !to) continue;
      const x1 = from.x + NODE_W;
      const y1 = from.y + NODE_H / 2;
      const x2 = to.x;
      const y2 = to.y + NODE_H / 2;
      const mid = (x1 + x2) / 2;
      edges.push({ from: dep, to: task.id, path: `M${x1},${y1} C${mid},${y1} ${mid},${y2} ${x2 - 3},${y2}` });
    }
  }
  const width = PAD * 2 + keys.length * NODE_W + Math.max(0, keys.length - 1) * COL_GAP;
  return { nodes: [...position.values()], edges, loose, width, height };
}

/** "DPR-T-0014" → "T-0014" when every id in the set shares its prefix. */
export function shortIds(ids: string[]): (id: string) => string {
  const prefixes = new Set(ids.map((id) => id.split("-T-")[0]));
  return (id) => (prefixes.size === 1 ? id.replace(/^[A-Z0-9]+-(?=T-)/, "") : id);
}
