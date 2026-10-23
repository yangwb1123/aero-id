<script setup lang="ts">
import { computed } from "vue";
import { IrisAlert, IrisButton, IrisCard } from "@iris-ui-kit/vue";
import type { AeroIdClient } from "../api/aeroId";
import type { CommandPlan } from "../api/commandIntent";
import { useAccountScope } from "../hooks/accountContext";
import { useCapabilities } from "../hooks/capabilityContext";
import { useCommandPreview } from "../hooks/useCommandPreview";
import { useTaskNavigation } from "../hooks/useTaskNavigation";
import { browserCommandContext } from "./commandEligibility";
import CommandDispositionNotice from "./CommandDispositionNotice.vue";
import CommandPreviewDialog from "./CommandPreviewDialog.vue";

const props = defineProps<{
  client: AeroIdClient;
  source: string;
  datasets: string[];
}>();

const capabilities = useCapabilities();
const accountScope = useAccountScope();
const { select: openOriginalJob } = useTaskNavigation("jobs", () => undefined);
const {
  preview,
  busy,
  error,
  pending,
  abandoned,
  allowed,
  prepare,
  recover,
  confirmed,
} = useCommandPreview({
  client: () => props.client,
  channel: "account-jobs",
  accountID: () => browserCommandContext(accountScope?.())?.accountID,
  onReceipt: (intent) => {
    if (intent.receipt_id) openOriginalJob(intent.receipt_id);
  },
});

function normalizedScope(source: string, datasets: string[]): string[] {
  if (
    !Array.isArray(datasets) ||
    datasets.length === 0 ||
    datasets.length > 11 ||
    !datasets.every(
      (name) =>
        typeof name === "string" &&
        /^[a-z][a-z0-9-]*\.[a-z_]+$/.test(name) &&
        name.startsWith(`${source}.`),
    ) ||
    new Set(datasets).size !== datasets.length
  )
    return [];
  return [...datasets].sort();
}

const scopedDatasets = computed(() =>
  normalizedScope(props.source, props.datasets),
);
const currentAccountID = computed(
  () => browserCommandContext(accountScope?.())?.accountID,
);
const scopeIssue = computed(() => {
  if (!Array.isArray(props.datasets) || props.datasets.length === 0)
    return "尚无本次成功读取的非空同源范围；请先在上方显式选择并读取。改选、返回或清除结果不会沿用旧范围。";
  if (scopedDatasets.value.length === 0)
    return "本次范围不是唯一的当前来源 registry 名称；不会发送预览，也不把来源引用、原生 scope ID 或角色当作范围或授权。";
  return undefined;
});
const disabledDatasets = computed(() =>
  scopedDatasets.value.filter(
    (name) =>
      !capabilities?.()?.datasets.some(
        (item) =>
          item.name === name &&
          item.source === props.source &&
          item.registered &&
          item.enabled,
      ),
  ),
);
function plan(kind: "sync" | "export"): CommandPlan {
  return { kind, datasets: scopedDatasets.value };
}
const syncEligible = computed(
  () => scopedDatasets.value.length > 0 && allowed(plan("sync")),
);
const exportEligible = computed(
  () => scopedDatasets.value.length > 0 && allowed(plan("export")),
);
const canPrepare = computed(
  () =>
    !busy.value &&
    !pending.value &&
    scopedDatasets.value.length > 0 &&
    !scopeIssue.value,
);
const previewEligible = computed(() =>
  preview.value ? allowed(preview.value.plan, preview.value.account_id) : false,
);
function prepareScope(kind: "sync" | "export"): void {
  if (!canPrepare.value || !allowed(plan(kind))) return;
  void prepare(plan(kind));
}
</script>

<template>
  <section
    data-account-task-actions
    aria-label="同步与导出准备"
    class="account-task-actions"
  >
    <IrisCard variant="outline">
      <template #header>同步 / 导出（显式命令）</template>
      <IrisAlert tone="warning" title="读取摘要不等于提交任务">
        上方只读流程不会刷新来源或创建任务。这里只使用本次成功读取的非空同源
        registry 名称和当前账户上下文；不会把来源引用、原生 scope
        ID、角色或空选择当作命令范围或授权。准备后仍需在服务端预览中人工确认；确认只采用合法原回执进入既有
        Job 详情，不会自动 Run。
      </IrisAlert>
      <CommandDispositionNotice :records="abandoned" />
      <div v-if="pending" data-account-task-pending>
        <IrisAlert
          tone="warning"
          title="原意图未核实或回执已保留（不受改选/读取清除影响）"
        >
          {{ pending.intentID ?? "预览回应未确认（未返回意图 ID）" }}：无 ID
          时按原键仅 GET 查找，有 ID 时只查询原意图。NotFound 或 prepared
          都不证明处置完成；过期不换键，关闭页面不回滚。
          <IrisButton variant="outline" :disabled="busy" @click="void recover()"
            >查询原意图 / 回执</IrisButton
          >
        </IrisAlert>
      </div>
      <IrisAlert v-if="error" tone="danger">{{ error.message }}</IrisAlert>
      <IrisAlert v-if="scopeIssue" tone="info">{{ scopeIssue }}</IrisAlert>
      <section v-if="scopedDatasets.length" data-account-task-scope>
        <h3>本次成功读取范围</h3>
        <ul>
          <li v-for="name in scopedDatasets" :key="name">
            <code>{{ name }}</code>
          </li>
        </ul>
        <p class="muted">
          来源 {{ source }} · 目标账户
          <code>{{ currentAccountID ?? "当前上下文未确认" }}</code>
          （来自当前已核验浏览器上下文）；不是原生来源范围筛选。
        </p>
      </section>
      <IrisAlert
        v-if="disabledDatasets.length"
        tone="warning"
        title="来源摘要未启用或未确认"
      >
        {{
          disabledDatasets.join("、")
        }}：不能准备新的同步；仍可显式准备本地投影导出。未启用不会自动创建同步。
      </IrisAlert>
      <IrisAlert
        v-else-if="scopedDatasets.length && !syncEligible"
        tone="warning"
      >
        当前同步能力、来源或账户上下文未确认；不会自动发送预览。导出仍按当前导出资格独立判断。
      </IrisAlert>
      <div class="account-task-actions-buttons">
        <IrisButton
          :loading="busy"
          :disabled="!canPrepare || !syncEligible"
          @click="prepareScope('sync')"
          >准备同步本次范围</IrisButton
        >
        <IrisButton
          variant="outline"
          :loading="busy"
          :disabled="!canPrepare || !exportEligible"
          @click="prepareScope('export')"
          >准备加密导出本次范围</IrisButton
        >
      </div>
      <p class="muted">
        同步需要来源摘要已启用并满足当前 source.sync
        资格；导出只针对已有本地投影，不包含 Vault 字节或 IM
        正文。改选、读取、返回、刷新和能力变化都不会自动发命令；新准备必须重新满足当前动作资格。
      </p>
    </IrisCard>
    <CommandPreviewDialog
      v-if="preview"
      :key="preview.intent_id"
      :client="client"
      :intent="preview"
      :eligible="previewEligible"
      @close="preview = undefined"
      @executed="confirmed"
      @abandoned="confirmed"
    />
  </section>
</template>

<style scoped>
.account-task-actions {
  margin-block: 20px;
  min-width: 0;
}
.account-task-actions-buttons {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-block: 16px;
}
.account-task-actions li {
  overflow-wrap: anywhere;
  margin-block: 6px;
}
.account-task-actions p {
  line-height: 1.7;
  overflow-wrap: anywhere;
}
</style>
