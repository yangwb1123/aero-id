import type { Dataset } from "../types";
import { jobDatasetLabels, jobSourceLabels } from "./jobSummaryFields";

// Display-only labels from the published registry. Exact IDs remain visible and
// source enablement or menu presence is never treated as a command grant.
export interface CommandDatasetGroupItem extends Dataset {
  businessName: string;
}
export interface CommandDatasetGroup {
  source: string;
  sourceLabel: string;
  items: CommandDatasetGroupItem[];
}
export interface CommandDatasetGroupState {
  selectedCount: number;
  allSelected: boolean;
  noneSelected: boolean;
}

export function commandDatasetBusinessName(name: string): string {
  return Object.hasOwn(jobDatasetLabels, name)
    ? jobDatasetLabels[name]
    : "数据集业务名未在展示注册表";
}
export function commandSourceBusinessName(source: string): string {
  return Object.hasOwn(jobSourceLabels, source)
    ? jobSourceLabels[source]
    : "来源业务名未在展示注册表";
}
export function groupCommandDatasets(
  datasets: readonly Dataset[],
): CommandDatasetGroup[] {
  const groups = new Map<string, CommandDatasetGroup>();
  const seen = new Set<string>();
  for (const dataset of datasets) {
    if (seen.has(dataset.name)) continue;
    seen.add(dataset.name);
    let group = groups.get(dataset.source);
    if (!group) {
      group = {
        source: dataset.source,
        sourceLabel: commandSourceBusinessName(dataset.source),
        items: [],
      };
      groups.set(dataset.source, group);
    }
    group.items.push({
      ...dataset,
      businessName: commandDatasetBusinessName(dataset.name),
    });
  }
  return [...groups.values()];
}
export function selectCommandDataset(
  selected: readonly string[],
  name: string,
  enabled: boolean,
): string[] {
  return enabled
    ? [...new Set([...selected, name])]
    : selected.filter((value) => value !== name);
}
export function selectCommandDatasetGroup(
  selected: readonly string[],
  group: CommandDatasetGroup,
  enabled: boolean,
): string[] {
  if (!enabled) {
    const removed = new Set(group.items.map((item) => item.name));
    return selected.filter((value) => !removed.has(value));
  }
  return [...new Set([...selected, ...group.items.map((item) => item.name)])];
}
export function commandDatasetGroupState(
  selected: readonly string[],
  group: CommandDatasetGroup,
): CommandDatasetGroupState {
  const selectedCount = group.items.filter((item) =>
    selected.includes(item.name),
  ).length;
  return {
    selectedCount,
    allSelected: group.items.length > 0 && selectedCount === group.items.length,
    noneSelected: selectedCount === 0,
  };
}
