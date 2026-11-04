import { describe, expect, it } from "vitest";
import type { Dataset } from "../types";
import {
  commandDatasetBusinessName,
  commandDatasetGroupState,
  groupCommandDatasets,
  selectCommandDataset,
  selectCommandDatasetGroup,
} from "./commandDatasetGroups";

const datasets: Dataset[] = [
  { name: "aero-vault.usage", source: "aero-vault", pii: false },
  { name: "aero-im.workspaces", source: "aero-im", pii: false },
  { name: "aero-vault.buckets", source: "aero-vault", pii: false },
  { name: "snaplink.identity", source: "snaplink", pii: true },
];

describe("command dataset business groups", () => {
  it("groups by source while preserving first source and dataset input order", () => {
    const groups = groupCommandDatasets(datasets);
    expect(groups.map((group) => group.source)).toEqual([
      "aero-vault",
      "aero-im",
      "snaplink",
    ]);
    expect(groups.map((group) => group.sourceLabel)).toEqual([
      "Aero Vault",
      "Aero IM",
      "Snaplink",
    ]);
    expect(groups.map((group) => group.items.map((item) => item.name))).toEqual(
      [
        ["aero-vault.usage", "aero-vault.buckets"],
        ["aero-im.workspaces"],
        ["snaplink.identity"],
      ],
    );
    expect(groups[0].items[0].businessName).toBe("Vault 用量");
    expect(groups[0].items[1].businessName).toBe("Vault 桶引用");
    expect(groups[2].items[0]).toMatchObject({
      businessName: "Snaplink 身份",
      name: "snaplink.identity",
      pii: true,
    });
  });

  it("shows exact IDs without inventing labels for unknown registry entries", () => {
    expect(commandDatasetBusinessName("aero-im.activity_summary")).toBe(
      "IM 活动摘要",
    );
    expect(commandDatasetBusinessName("aero-vault.retired")).toBe(
      "数据集业务名未在展示注册表",
    );
    const [group] = groupCommandDatasets([
      { name: "aero-vault.retired", source: "aero-vault", pii: false },
      { name: "unregistered.dataset", source: "unregistered", pii: false },
    ]);
    expect(group.items[0]).toMatchObject({
      name: "aero-vault.retired",
      businessName: "数据集业务名未在展示注册表",
    });
    expect(group.source).toBe("aero-vault");
  });

  it("keeps the original selected/change append, dedupe and clear order", () => {
    expect(
      selectCommandDataset(["aero-im.workspaces"], "aero-vault.usage", true),
    ).toEqual(["aero-im.workspaces", "aero-vault.usage"]);
    expect(
      selectCommandDataset(
        ["aero-im.workspaces", "aero-vault.usage"],
        "aero-vault.usage",
        true,
      ),
    ).toEqual(["aero-im.workspaces", "aero-vault.usage"]);
    expect(
      selectCommandDataset(
        ["aero-im.workspaces", "aero-vault.usage"],
        "aero-im.workspaces",
        false,
      ),
    ).toEqual(["aero-vault.usage"]);
    expect(
      selectCommandDataset(["old.unknown"], "aero-vault.usage", true),
    ).toEqual(["old.unknown", "aero-vault.usage"]);
  });

  it("selects or clears only the explicit group without touching other groups", () => {
    const groups = groupCommandDatasets(datasets);
    const vault = groups[0];
    const selected = ["snaplink.identity", "aero-im.workspaces"];
    expect(selectCommandDatasetGroup(selected, vault, true)).toEqual([
      "snaplink.identity",
      "aero-im.workspaces",
      "aero-vault.usage",
      "aero-vault.buckets",
    ]);
    expect(
      selectCommandDatasetGroup(
        [
          "aero-vault.usage",
          "snaplink.identity",
          "aero-vault.buckets",
          "aero-im.workspaces",
        ],
        vault,
        false,
      ),
    ).toEqual(["snaplink.identity", "aero-im.workspaces"]);
    expect(commandDatasetGroupState(["aero-vault.usage"], vault)).toEqual({
      selectedCount: 1,
      allSelected: false,
      noneSelected: false,
    });
    expect(
      commandDatasetGroupState(
        ["aero-vault.usage", "aero-vault.buckets"],
        vault,
      ),
    ).toEqual({ selectedCount: 2, allSelected: true, noneSelected: false });
    expect(commandDatasetGroupState([], vault)).toEqual({
      selectedCount: 0,
      allSelected: false,
      noneSelected: true,
    });
  });
});
