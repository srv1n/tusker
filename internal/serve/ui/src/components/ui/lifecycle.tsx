import { useState, type ReactNode } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";
import { useArchived } from "@/lib/queries";
import { cn } from "@/lib/cn";

/** One "N dormant" / "N archived" line that reveals what a view hides by default. */
export function FoldToggle({ open, onToggle, children, className, ...rest }: {
  open: boolean;
  onToggle: () => void;
  children: ReactNode;
  className?: string;
} & Record<`data-${string}`, string | undefined>) {
  return (
    <button type="button" onClick={onToggle} aria-expanded={open} className={cn("flex items-center gap-1.5 text-[12.5px] text-muted hover:text-ink", className)} {...rest}>
      {open ? <ChevronDown size={14} aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}
      {children}
    </button>
  );
}

/** Why a parked (idea) task waits; null for any other task. */
export function parkReasonOf(task: { rawStatus?: string; status?: string; parkReason?: string }): string | null {
  const status = task.rawStatus ?? task.status;
  return task.parkReason && (status === "idea" || status === "parked") ? task.parkReason : null;
}

export function ParkedReason({ reason, className }: { reason?: string | null; className?: string }) {
  if (!reason) return null;
  return <span data-parked-reason className={cn("text-[11.5px] leading-4 text-muted", className)} title={reason}>Parked: {reason}</span>;
}

/**
 * The "N archived" link and the read-only archive rows behind it. Pass `epicId`
 * to list one epic's tasks and `count` when the caller already knows it (the
 * list is then fetched only on open).
 */
export function ArchivedSection({ projectId, epicId, count, className }: { projectId: string; epicId?: string; count?: number; className?: string }) {
  const [open, setOpen] = useState(false);
  const archived = useArchived(projectId, count === undefined || open);
  const items = (archived.data?.items ?? []).filter((item) => (epicId ? item.kind === "task" && (item.epicId === epicId || item.waveId === epicId) : true));
  const total = count ?? items.length;
  if (total === 0) return null;
  return (
    <section className={className} data-archived-section>
      <FoldToggle open={open} onToggle={() => setOpen(!open)} data-archived-toggle="">{total} archived</FoldToggle>
      {open && (
        archived.isError ? (
          <p className="mt-2 text-[12px] text-fail">The archive could not be read.</p>
        ) : (
          <ul aria-label="Archived" className="mt-2 max-h-72 divide-y divide-line-soft overflow-y-auto rounded-lg border border-line bg-raised">
            {items.map((item) => (
              <li key={`${item.kind}-${item.id}`} data-archived-row={item.id} className="grid grid-cols-[6.5rem_5.5rem_5.5rem_minmax(0,1fr)] items-baseline gap-x-3 px-3 py-1.5 text-[12.5px]">
                <span className="truncate font-mono text-[11.5px] text-muted">{item.id}</span>
                <span className="truncate text-[11.5px] text-faint">{item.status}</span>
                <span className="text-[11.5px] text-faint">{item.closedAt ? item.closedAt.slice(0, 10) : ""}</span>
                <span className="min-w-0 truncate text-muted" title={item.title}>{item.title}</span>
              </li>
            ))}
          </ul>
        )
      )}
    </section>
  );
}
