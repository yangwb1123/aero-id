<script setup lang="ts">
import { computed } from "vue";
import { IrisButton, IrisCheckbox } from "@iris-ui-kit/vue";
import type { Dataset } from "../types";
import {
  commandDatasetGroupState,
  groupCommandDatasets,
  selectCommandDataset,
  selectCommandDatasetGroup,
  type CommandDatasetGroup,
} from "./commandDatasetGroups";
const props = defineProps<{
  datasets: Dataset[];
  selected: string[];
  disabled?: boolean;
}>();
const emit = defineEmits<{ change: [datasets: string[]] }>();
const groups = computed(() => groupCommandDatasets(props.datasets));
function state(group: CommandDatasetGroup) {
  return commandDatasetGroupState(props.selected, group);
}
function select(name: string, enabled: boolean): void {
  if (props.disabled) return;
  emit("change", selectCommandDataset(props.selected, name, enabled));
}
function selectGroup(group: CommandDatasetGroup, enabled: boolean): void {
  if (props.disabled) return;
  emit("change", selectCommandDatasetGroup(props.selected, group, enabled));
}
</script>
<template>
  <fieldset
    class="dataset-selection"
    :disabled="disabled"
    data-dataset-selection
  >
    <legend :data-dataset-selected-count="selected.length">
      显式选择数据集（{{ selected.length }} 项）
    </legend>
    <p>
      不隐含“全部来源”。导出仅含核心资料和所选本地投影引用，不含 Vault
      字节或完整 IM 消息。擦除会影响本地账户内容；源授权/启用、Legal Hold
      和跨区域删除证明不能从选项推断。
    </p>
    <p class="dataset-group-note">
      按发布来源分组；组内全选/清除只在明确点击时改变本组，不推断其他来源、全部范围或来源命令授权。
    </p>
    <section
      v-for="group in groups"
      :key="group.source"
      class="dataset-source-group"
      :data-dataset-group="group.source"
      :aria-label="`${group.sourceLabel} 来源数据集`"
    >
      <div class="dataset-group-header">
        <h3 class="dataset-group-title">
          <span>{{ group.sourceLabel }}</span>
          <code class="dataset-source-id">{{ group.source }}</code>
          <span class="dataset-group-count"
            >{{ state(group).selectedCount }} /
            {{ group.items.length }} 项</span
          >
        </h3>
        <div class="dataset-group-actions">
          <IrisButton
            size="sm"
            variant="ghost"
            :disabled="disabled || state(group).allSelected"
            :aria-label="`全选 ${group.sourceLabel}（${group.source}）数据组`"
            data-dataset-group-action="select"
            @click="selectGroup(group, true)"
            >全选本组</IrisButton
          >
          <IrisButton
            size="sm"
            variant="outline"
            :disabled="disabled || state(group).noneSelected"
            :aria-label="`清除 ${group.sourceLabel}（${group.source}）数据组选择`"
            data-dataset-group-action="clear"
            @click="selectGroup(group, false)"
            >清除本组</IrisButton
          >
        </div>
      </div>
      <div
        v-for="dataset in group.items"
        :key="dataset.name"
        class="dataset-option"
        :data-dataset-name="dataset.name"
      >
        <IrisCheckbox
          :disabled="disabled"
          :model-value="selected.includes(dataset.name)"
          @update:model-value="select(dataset.name, $event)"
        >
          <span class="dataset-labels">
            <span class="dataset-business-name">{{
              dataset.businessName
            }}</span>
            <code class="dataset-registry-name">{{ dataset.name }}</code>
            <span v-if="dataset.pii" class="dataset-pii">PII</span>
          </span>
        </IrisCheckbox>
      </div>
    </section>
    <p v-if="!groups.length">
      当前未返回可选择的数据集；不能据此推断来源全量为空或全部范围。
    </p>
  </fieldset>
</template>
<style scoped>
.dataset-selection {
  display: grid;
  gap: 12px;
  min-width: 0;
  padding: 0;
  border: 0;
}
.dataset-selection p {
  margin: 0;
}
.dataset-group-note {
  color: var(--iris-muted);
}
.dataset-source-group {
  display: grid;
  gap: 10px;
  min-width: 0;
  padding: 12px;
  border: 1px solid var(--iris-border);
  border-radius: var(--iris-radius-md);
}
.dataset-group-header {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-width: 0;
}
.dataset-group-title {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 8px;
  min-width: 0;
  margin: 0;
  font-size: 15px;
}
.dataset-source-id,
.dataset-registry-name {
  overflow-wrap: anywhere;
}
.dataset-source-id {
  font-size: 12px;
  color: var(--iris-muted);
}
.dataset-group-count {
  font-size: 12px;
  font-weight: 400;
  color: var(--iris-muted);
}
.dataset-group-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.dataset-option {
  min-width: 0;
}
.dataset-option :deep(label) {
  max-width: 100%;
}
.dataset-labels {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 8px;
  min-width: 0;
  overflow-wrap: anywhere;
}
.dataset-business-name {
  font-weight: 500;
}
.dataset-registry-name {
  font-size: 12px;
  color: var(--iris-muted);
}
.dataset-pii {
  font-size: 12px;
  color: var(--iris-warning);
}
</style>
