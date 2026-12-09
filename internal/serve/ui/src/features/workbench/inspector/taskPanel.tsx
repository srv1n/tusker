import { useCallback, useEffect, type KeyboardEvent, type MouseEvent, type ReactNode } from "react";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { useRun, useTask } from "@/lib/queries";
import type { WaveReviewMember } from "@/types/domain";
import { TaskInspector } from "./TaskInspector";

/*
  The ticket slide-over. Any task row anywhere in a project opens the one
  TaskInspector from the right; the open ticket lives in the URL as ?task=ID
  (validated on the project route), so back, forward and reload keep it.
  Rows mark themselves with data-task-row; Up/Down and j/k walk those rows in
  page order while the panel is open; Esc or a click outside closes it.
*/

type Navigate = ReturnType<typeof useNavigate>;

function setTask(navigate: Navigate, task: string | undefined, replace = false) {
  void navigate({ to: ".", replace, resetScroll: false, search: ((prev: Record<string, unknown>) => ({ ...prev, task })) as never });
}

export function useTaskPanel() {
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as { task?: unknown };
  const taskId = typeof search.task === "string" && search.task ? search.task : undefined;
  const open = useCallback((id: string) => setTask(navigate, id), [navigate]);
  const move = useCallback((id: string) => setTask(navigate, id, true), [navigate]);
  const close = useCallback(() => setTask(navigate, undefined), [navigate]);
  return { taskId, open, move, close };
}

/** Clicks on a link, button or field inside a row keep their own meaning. */
function fromNestedControl(event: MouseEvent<HTMLElement>): boolean {
  const control = (event.target as Element | null)?.closest?.("a,button,input,select,textarea,summary,label,[data-row-ignore]");
  return !!control && control !== event.currentTarget && event.currentTarget.contains(control);
}

/** Hover, focus and selected styles for a whole-row task opener. */
export const TASK_ROW_CLASS = "cursor-pointer outline-none transition-colors hover:bg-hover focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-accent/40 data-[selected=true]:bg-hover";

/** Props that make a whole element open `id` in the slide-over on click or Enter. */
export function useTaskRow() {
  const { taskId, open } = useTaskPanel();
  return (id: string, label?: string) => ({
    "data-task-row": id,
    "data-selected": taskId === id ? "true" : undefined,
    role: "button" as const,
    tabIndex: 0,
    "aria-haspopup": "dialog" as const,
    "aria-label": label,
    onClick: (event: MouseEvent<HTMLElement>) => {
      if (!fromNestedControl(event)) open(id);
    },
    onKeyDown: (event: KeyboardEvent<HTMLElement>) => {
      if ((event.key === "Enter" || event.key === " ") && event.target === event.currentTarget) {
        event.preventDefault();
        open(id);
      }
    },
  });
}

/** The task ids of the rows on screen, in page order, once each. */
export function taskRowIds(root: ParentNode = document): string[] {
  const ids: string[] = [];
  root.querySelectorAll<HTMLElement>("[data-task-row]").forEach((row) => {
    const id = row.dataset.taskRow;
    if (id && !ids.includes(id)) ids.push(id);
  });
  return ids;
}

function rowFor(id: string): HTMLElement | undefined {
  return Array.from(document.querySelectorAll<HTMLElement>("[data-task-row]")).find((row) => row.dataset.taskRow === id);
}

/** The row after (delta 1) or before (delta -1) `current`; the first row when current is off screen. */
export function neighbourTask(ids: string[], current: string | undefined, delta: 1 | -1): string | undefined {
  const at = current ? ids.indexOf(current) : -1;
  if (at < 0) return ids[delta > 0 ? 0 : ids.length - 1];
  return ids[at + delta];
}

function typing(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null;
  return !!el && (el.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(el.tagName));
}

const NEXT: Record<string, 1 | -1> = { ArrowDown: 1, j: 1, ArrowUp: -1, k: -1 };

/**
 * Mount once per screen. Renders the ticket for ?task= with an optional
 * "why it is here" block from the screen (in-flight evidence, landing, needs).
 */
export function TaskSlideOver({ context, reviewMember }: { context?: (taskId: string) => ReactNode; reviewMember?: (taskId: string) => WaveReviewMember | undefined }) {
  const { taskId, move, close } = useTaskPanel();

  useEffect(() => {
    if (!taskId) return;
    const onKey = (event: globalThis.KeyboardEvent) => {
      const delta = NEXT[event.key];
      if (!delta || event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey || typing(event.target)) return;
      const next = neighbourTask(taskRowIds(), taskId, delta);
      if (!next || next === taskId) return;
      event.preventDefault();
      move(next);
      rowFor(next)?.scrollIntoView?.({ block: "nearest" });
    };
    const onDown = (event: globalThis.MouseEvent) => {
      const target = event.target as Element | null;
      if (!target?.closest || !target.isConnected) return;
      // Rows switch the ticket; the panel, its scrim and other dialogs keep it.
      if (target.closest(".wux-inspector, [data-task-row], [data-testid='inspector-scrim'], [role='dialog'], [role='alertdialog']")) return;
      close();
    };
    document.addEventListener("keydown", onKey);
    document.addEventListener("mousedown", onDown);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("mousedown", onDown);
    };
  }, [taskId, move, close]);

  if (!taskId) return null;
  return <LoadedSlideOver taskId={taskId} context={context?.(taskId)} reviewMember={reviewMember?.(taskId)} onClose={() => {
    close();
    rowFor(taskId)?.focus();
  }} />;
}

function LoadedSlideOver({ taskId, context, reviewMember, onClose }: { taskId: string; context?: ReactNode; reviewMember?: WaveReviewMember; onClose: () => void }) {
  const { projectId = "" } = useParams({ strict: false }) as { projectId?: string };
  const navigate = useNavigate();
  const task = useTask(taskId, projectId);
  const run = useRun(taskId, false, projectId);
  return (
    <TaskInspector
      selectedTaskId={taskId}
      task={task.data ?? null}
      run={run.data ?? null}
      loading={task.isPending}
      error={task.error instanceof Error ? task.error.message : undefined}
      reviewMember={reviewMember}
      context={context}
      onClose={onClose}
      onOpenTask={(id) => navigate({ to: "/p/$projectId/tasks/$taskId", params: { projectId, taskId: id } })}
    />
  );
}
