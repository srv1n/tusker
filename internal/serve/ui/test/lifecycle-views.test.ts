import { describe, expect, test } from "bun:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { WaveList } from "../src/features/workbench/overview/WaveList";
import { parkReasonOf } from "../src/components/ui/lifecycle";
import { sampleState } from "../src/features/workbench/overview/previewFixtures";
import type { WaveListItem } from "../src/types/domain";

const wave = (id: string, extra: Partial<WaveListItem> = {}): WaveListItem =>
  ({ id, title: `Title ${id}`, status: "open", state: sampleState("planned"), authorization: "armed", memberCount: 1, doneCount: 0, ...extra });

describe("lifecycle views", () => {
  test("the waves list hides dormant waves behind one toggle and shows lastTouched", () => {
    const html = renderToStaticMarkup(createElement(WaveList, {
      waves: [wave("W-1", { lastTouched: new Date(Date.now() - 3 * 86_400_000).toISOString() }), wave("W-2", { dormant: true })],
      query: "", onOpenWave: () => {}, loading: false,
    }));
    expect(html).toContain("Title W-1");
    expect(html).not.toContain("Title W-2");
    expect(html).toContain("1 dormant");
    expect(html).toContain("3d ago");
  });

  test("a parked task shows its reason only for idea status", () => {
    expect(parkReasonOf({ rawStatus: "idea", parkReason: "waiting on pricing" })).toBe("waiting on pricing");
    expect(parkReasonOf({ rawStatus: "backlog", parkReason: "stale" })).toBeNull();
    expect(parkReasonOf({ rawStatus: "idea" })).toBeNull();
  });
});
