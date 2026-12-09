import type { ReactNode } from "react";
import { Link, useParams, useSearch } from "@tanstack/react-router";
import { ArrowRight, Waves } from "lucide-react";
import { useNow, useProjects } from "@/lib/queries";
import { NeedsYouList, UrlTabs, groupNeeds, needCategory, nowTaskContext } from "@/features/now/NowSections";
import { TaskSlideOver } from "@/features/workbench/inspector/taskPanel";
import { projectContainsCheckout, type ProjectSummary } from "@/types/domain";
import { ProjectRegistrationRepair } from "./ProjectRegistrationRepair";
import {
  ProductEmpty,
  ProductLoading,
  ProductPage,
  ProductRow,
  ProductSection,
  ProductStatus,
  ProductUnavailable,
} from "./shared";

function plural(count: number, noun: string) {
  return `${count} ${noun}${count === 1 ? "" : "s"}`;
}

function projectHref(projectId: string) {
  return `/p/${encodeURIComponent(projectId)}/`;
}

function ProjectLink({ projectId, children }: { projectId: string; children: ReactNode }) {
  return (
    <a className="text-[12px] font-medium text-info hover:text-ink" href={projectHref(projectId)}>
      {children}
    </a>
  );
}

/**
 * Cross-project briefing. The only global data source is the project rollup:
 * no omitted project id is interpreted as an aggregate runs/tasks/waves API.
 */
export function GlobalToday() {
  const projectsQ = useProjects();
  const projects = projectsQ.data ?? [];
  const attentionProjects = projects.filter((project) => project.needsCount > 0);
  const workingProjects = projects.filter((project) => project.activeRuns > 0);
  const attentionCount = attentionProjects.reduce((total, project) => total + project.needsCount, 0);

  return (
    <ProductPage
      title="Today"
      intro={
        projectsQ.isLoading
          ? "Loading the registered project rollups…"
          : attentionCount > 0
            ? `${plural(attentionCount, "item")} need your attention across ${plural(attentionProjects.length, "project")}.`
            : `Nothing needs you across ${plural(projects.length, "registered project")}.`
      }
      wide
    >
      {projectsQ.isError ? (
        <ProductUnavailable>Project rollups could not be read. Nothing below is inferred from partial data.</ProductUnavailable>
      ) : projectsQ.isLoading ? (
        <ProductLoading rows={4} />
      ) : projects.length === 0 ? (
        <ProductEmpty
          title="Connect your first project"
          detail="Once a project is registered, Today will show only its available project rollup. Registration does not enable automation."
        />
      ) : (
        <>
          {attentionProjects.length > 0 && (
            <ProductSection title="Needs your attention" count={attentionCount}>
              <div>
                {attentionProjects.map((project) => (
                  <ProjectRollupRow key={project.id} project={project} kind="attention" />
                ))}
              </div>
            </ProductSection>
          )}

          {attentionProjects.length === 0 && (
            <div className="mb-12 border-y border-line py-7">
              <div className="text-[21px] font-semibold tracking-[-0.025em] text-ink">Nothing needs you.</div>
              <p className="mt-1 text-[14px] text-muted">
                Tusker will interrupt only when a project records a human-owned need.
              </p>
            </div>
          )}

          <ProductSection title="Working across projects" count={workingProjects.length}>
            {workingProjects.length > 0 ? (
              <div>
                {workingProjects.map((project) => (
                  <ProjectRollupRow key={project.id} project={project} kind="working" />
                ))}
              </div>
            ) : (
              <ProductEmpty
                title="No project reports active work"
                detail="This summary uses each project's active-run rollup; delivery history is intentionally not guessed from it."
              />
            )}
          </ProductSection>
        </>
      )}
    </ProductPage>
  );
}

function ProjectRollupRow({ project, kind }: { project: ProjectSummary; kind: "attention" | "working" }) {
  const isAttention = kind === "attention";
  const title = isAttention
    ? `${plural(project.needsCount, "item")} need your attention`
    : `${plural(project.activeRuns, "active run")}`;
  const health = project.health.trim() || "status unavailable";

  return (
    <ProductRow
      meta={project.name}
      title={title}
      detail={isAttention ? "Open the project to see the exact decision or action." : `Project health: ${health}.`}
      status={
        <ProductStatus tone={isAttention ? "warn" : "info"}>
          {isAttention ? "Needs you" : "Working"}
        </ProductStatus>
      }
      action={<ProjectLink projectId={project.id}>Open project <ArrowRight className="inline" size={13} /></ProjectLink>}
    />
  );
}

/**
 * The project Inbox: everything waiting on you, each row saying in plain words
 * what to do, then a short view of what is in flight and what landed today.
 * Every list comes from one read (/api/now), the same one Work › Now shows.
 */
export function ProjectToday() {
  const { projectId } = useParams({ strict: false }) as { projectId: string };
  const search = useSearch({ strict: false }) as { tab?: InboxTab };
  const tab: InboxTab = search.tab ?? "action";
  const projectsQ = useProjects();
  const nowQ = useNow(projectId);

  const group = projectsQ.data?.find((item) => projectContainsCheckout(item, projectId));
  const checkout = group?.checkouts?.find((item) => item.id === projectId);
  const project = group && checkout ? { ...group, id: checkout.id, repoRoot: checkout.repoRoot, vaultRoot: checkout.vaultRoot, health: checkout.health, lastError: checkout.error } : group;
  const view = nowQ.data;
  const needs = view?.needsYou ?? [];
  const inFlight = view?.inFlight ?? [];
  const landed = view?.landed ?? [];
  const live = groupNeeds(needs).filter((group) => !group.dormant);
  const liveCount = (category?: InboxTab) => live.filter((group) => !category || category === "all" || group.category === category).length;
  const shown = tab === "all" ? needs : needs.filter((need) => needCategory(need) === tab);

  if (projectsQ.isError) {
    return <ProductPage title="Inbox" eyebrow={projectId}><ProductUnavailable>Project registration could not be read.</ProductUnavailable></ProductPage>;
  }

  if (projectsQ.data && !project) {
    return (
      <ProductPage title="Project not found" eyebrow={projectId}>
        <ProductEmpty title="This project is not registered" detail="Choose a registered project before viewing its delivery briefing." />
      </ProductPage>
    );
  }

  return (
    <ProductPage
      title={project?.name ?? projectId}
      eyebrow="Inbox"
      intro={
        !view
          ? "Reading the project…"
          : `${plural(view.needsYouLive ?? live.length, "item")} waiting on you · ${inFlight.length} in flight · ${landed.length} landed today.`
      }
      actions={
        <Link
          className="inline-flex min-h-9 items-center gap-2 rounded-[3px] border border-line bg-raised px-3 text-[12px] font-semibold text-ink hover:border-ink hover:bg-hover"
          to="/p/$projectId/now"
          params={{ projectId }}
        >
          <Waves size={14} />
          Work
        </Link>
      }
    >
      {project?.health === "error" && (
        <ProjectRegistrationRepair project={project} needsAttention />
      )}
      {nowQ.isError ? (
        <ProductUnavailable>The project could not be read. Tusker is not treating a missing response as an empty inbox.</ProductUnavailable>
      ) : !view ? (
        <ProductLoading rows={3} />
      ) : (
        <>
          <UrlTabs<InboxTab>
            label="Inbox"
            current={tab}
            tabs={[
              { key: "action", label: "Your action", count: liveCount("action") },
              { key: "review", label: "Review", count: liveCount("review") },
              { key: "escalation", label: "Escalations", count: liveCount("escalation") },
              { key: "all", label: "All", count: liveCount() },
            ]}
          />
          <div role="tabpanel" data-inbox-tab={tab}>
            <NeedsYouList needs={shown} title={INBOX_TITLE[tab]} dormantDays={view.dormantDays} empty={INBOX_EMPTY[tab]} />
          </div>
        </>
      )}
      <TaskSlideOver context={nowTaskContext(view)} />
    </ProductPage>
  );
}

type InboxTab = "action" | "review" | "escalation" | "all";

const INBOX_TITLE: Record<InboxTab, string> = {
  action: "Your action",
  review: "Waiting for your review",
  escalation: "Escalations",
  all: "Waiting on you",
};

const INBOX_EMPTY: Record<InboxTab, string> = {
  action: "No gate, question or failed run is waiting on you.",
  review: "Nothing is waiting for your review.",
  escalation: "No open escalation.",
  all: "Nothing is waiting on you.",
};
