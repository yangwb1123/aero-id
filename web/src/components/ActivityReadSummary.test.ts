import { afterEach, describe, expect, it, vi } from "vitest";
import ActivityReadSummary from "./ActivityReadSummary.vue";
import { mountCommandTest, unmountCommandTests } from "./commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () => {
  const { defineComponent, h } = await import("vue");
  return {
    IrisAlert: defineComponent({
      props: { title: String },
      setup:
        (props, { slots }) =>
        () =>
          h("aside", [h("strong", props.title), slots.default?.()]),
    }),
  };
});
afterEach(unmountCommandTests);

describe("readable local activity metadata", () => {
  it("shows actual partial, source failure, stale scope and the distinct aggregation generation time", () => {
    const { root } = mountCommandTest(ActivityReadSummary, {
      pageNumber: 2,
      page: {
        items: [],
        partial: true,
        generated_at: "2026-10-25T22:15:00Z",
        source_errors: { "aero-im": "source.unavailable" },
        stale_datasets: ["aero-im.activity_summary"],
      },
    });
    expect(root.textContent).toContain("第 2 页");
    expect(root.textContent).toContain("部分结果：本次聚合标记 partial=true");
    expect(root.textContent).toContain("aero-im：source.unavailable");
    expect(root.textContent).toContain("aero-im.activity_summary");
    expect(root.querySelector("time")?.dateTime).toBe("2026-10-25T22:15:00Z");
    expect(root.textContent).toContain("本次聚合生成时间");
    expect(root.textContent).toContain(
      "不是事件发生时间、来源版本或新鲜度/因果水位",
    );
    expect(root.textContent).toContain("没有 coverage/complete 契约");
  });

  it("does not treat false, empty error reports and no stale datasets as fresh or complete", () => {
    const { root } = mountCommandTest(ActivityReadSummary, {
      pageNumber: 1,
      page: {
        items: [],
        partial: false,
        source_errors: {},
        stale_datasets: [],
      },
    });
    expect(root.textContent).toContain("partial=false");
    expect(root.textContent).toContain("不代表完整覆盖");
    expect(root.textContent).toContain("本次未报告来源故障，不代表来源健康");
    expect(root.textContent).toContain("本次未报告陈旧数据集，不代表来源新鲜");
    expect(root.textContent).toContain("生成时间未知：响应未提供");
    expect(root.textContent).toContain("空页不证明来源全量为空");
    expect(root.querySelector("time")).toBeNull();
  });

  it("keeps each missing metadata field visibly unknown, not false, zero or a fabricated timestamp", () => {
    const { root } = mountCommandTest(ActivityReadSummary, {
      pageNumber: 1,
      page: { items: [] },
    });
    expect(root.textContent).toContain("部分状态未知：响应未提供 partial");
    expect(root.textContent).toContain("来源故障状态未知：响应未提供");
    expect(root.textContent).toContain("陈旧范围未知：响应未提供");
    expect(root.textContent).not.toContain("partial=false");
    expect(root.textContent).not.toContain("本次未报告来源故障");
    expect(root.textContent).not.toContain("本次未报告陈旧数据集");
  });

  it("recognizes serialized nil reports without inventing source health", () => {
    const { root } = mountCommandTest(ActivityReadSummary, {
      pageNumber: 1,
      page: { items: [], source_errors: null, stale_datasets: null },
    });
    expect(root.textContent).toContain("本次未报告来源故障，不代表来源健康");
    expect(root.textContent).toContain("本次未报告陈旧数据集，不代表来源新鲜");
    expect(root.textContent).toContain("部分状态未知");
  });
});
