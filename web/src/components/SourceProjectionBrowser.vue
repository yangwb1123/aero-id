<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { IrisAlert, IrisButton } from "@iris-ui-kit/vue";
import { AeroIdError, type AeroIdClient } from "../api/aeroId";
import type { JsonRecord } from "../types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import AccountDataPanel from "./AccountDataPanel.vue";
import AccountDataTaskActions from "./AccountDataTaskActions.vue";
import PageError from "./PageError.vue";
import PageLoading from "./PageLoading.vue";
import { isProjectionSource } from "./sourceProjectionScope";
const props = defineProps<{
  client: AeroIdClient;
  reference: JsonRecord;
  canRead: boolean;
}>();
defineEmits<{ close: [] }>();
const source = computed(() =>
  isProjectionSource(props.reference.source)
    ? props.reference.source
    : undefined,
);
const taskScope = ref<string[]>([]);
function setTaskScope(datasets: string[]): void {
  taskScope.value = source.value
    ? datasets.filter((name) => name.startsWith(`${source.value}.`))
    : [];
}
watch(
  () => props.canRead,
  (allowed) => {
    if (!allowed) taskScope.value = [];
  },
);
watch(source, () => {
  taskScope.value = [];
});
const resource = useAsyncResource((signal) => {
  if (!props.canRead || !isProjectionSource(props.reference.source))
    throw new AeroIdError(
      0,
      "capability.unavailable",
      "当前来源读取资格未确认",
    );
  return props.client.listDatasets(signal);
});
function reload(): void {
  if (props.canRead && isProjectionSource(props.reference.source))
    resource.reload();
}
</script>

<template>
  <section
    data-source-data-browser
    aria-label="按来源选择账户投影"
    tabindex="-1"
  >
    <h3>按来源选择账户投影</h3>
    <IrisButton type="button" variant="outline" @click="$emit('close')"
      >返回来源范围</IrisButton
    >
    <p>所选来源：{{ reference.source_label }} · {{ reference.source }}</p>
    <p>
      原引用（仅返回上下文）：{{ reference.scope_label }} ·
      {{ reference.scope_id }}
    </p>
    <IrisAlert tone="warning" title="账户级投影，不是原生资源范围">
      来源引用仅帮助选择同源数据集；不是按原生租户、工作空间或桶 ID 过滤。
      下方读取当前账户的所选本地投影，不会把原生 ID
      或来源角色传作查询范围或授权。
      连接未启用仍可能有历史投影；上方读取不会刷新来源或创建任务。
      只有下方独立命令区在本次成功读取后再次显式准备、并经服务端预览人工确认，才会创建原同步/导出任务回执，不自动
      Run。
    </IrisAlert>
    <PageLoading v-if="resource.loading" />
    <PageError
      v-else-if="resource.error"
      :error="resource.error"
      :retry="reload"
    />
    <template v-else-if="resource.data && canRead && source">
      <AccountDataPanel
        :client="client"
        :datasets="resource.data"
        :source="source"
        @scope-change="setTaskScope"
      />
      <AccountDataTaskActions
        :client="client"
        :source="source"
        :datasets="taskScope"
      />
    </template>
  </section>
</template>

<style scoped>
section {
  margin-block: 16px;
  min-width: 0;
}
p {
  overflow-wrap: anywhere;
  line-height: 1.7;
}
[data-iris-alert] {
  margin-block: 16px;
}
</style>
