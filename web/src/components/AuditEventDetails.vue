<script setup lang="ts">
import { computed, ref } from "vue";
import { IrisAlert, IrisButton, IrisCard } from "@iris-ui-kit/vue";
import type { AeroIdClient } from "../api/aeroId";
import type { JsonRecord } from "../types";
import RecordTable from "./RecordTable.vue";
import { auditEventView, type AuditDisplayField } from "./auditFactSummary";
import type { RecordColumn } from "./table";
const props = defineProps<{ client: AeroIdClient; event: JsonRecord }>();
const emit = defineEmits<{ close: [] }>();
const verifying = ref(false);
const verifyError = ref<Error>();
const verified = ref(false);
const view = computed(() => auditEventView(props.event));
function recordOf(fields: AuditDisplayField[]): JsonRecord {
  return Object.fromEntries(fields.map(({ key, value }) => [key, value]));
}
function columnsOf(fields: AuditDisplayField[]): RecordColumn[] {
  return fields.map(({ key, label }) => ({ key, label }));
}
async function verify(): Promise<void> {
  verifying.value = true;
  verifyError.value = undefined;
  verified.value = false;
  const source =
    typeof props.event.source === "string" ? props.event.source : "";
  const partition =
    typeof props.event.partition_key === "string"
      ? props.event.partition_key
      : "";
  try {
    const result = await props.client.verifyAuditChain(source, partition);
    verified.value = result.verified === true;
    if (!verified.value) throw new Error("服务端未确认审计链完整");
  } catch (reason) {
    verifyError.value =
      reason instanceof Error ? reason : new Error("审计链验证失败");
  } finally {
    verifying.value = false;
  }
}
</script>

<template>
  <IrisCard variant="outline">
    <template #header>审计事实详情</template>
    <template #footer>
      <div class="detail-actions">
        <IrisButton size="sm" variant="ghost" @click="emit('close')"
          >关闭</IrisButton
        >
        <IrisButton
          size="sm"
          variant="outline"
          :loading="verifying"
          :disabled="!event.source || !event.partition_key"
          @click="void verify()"
          >验证所属分区链</IrisButton
        >
      </div>
    </template>
    <IrisAlert v-if="verified" tone="success" title="审计链验证通过"
      >aero-id 已重新计算并验证 {{ view.source }} /
      {{ view.partition }} 分区的版本化哈希链。</IrisAlert
    >
    <IrisAlert v-if="verifyError" tone="danger" title="审计链验证失败">{{
      verifyError.message
    }}</IrisAlert>
    <p class="muted">
      本详情是本地审计事实的只读展示，不证明来源当前效果、当前授权、回滚完成或完整历史。
    </p>
    <h3 class="detail-heading">事实核心字段</h3>
    <RecordTable
      :records="[recordOf(view.facts)]"
      :columns="columnsOf(view.facts)"
    />
    <h3 class="detail-heading">关联标识</h3>
    <p class="muted">
      以下标识逐字段显示；缺失或类型无效时不借用其他 ID 补位。
    </p>
    <RecordTable
      :records="[recordOf(view.identifiers)]"
      :columns="columnsOf(view.identifiers)"
    />
    <h3 class="detail-heading">业务说明</h3>
    <p v-if="view.business.mapped" class="audit-business">
      {{ view.business.description }}
    </p>
    <IrisAlert v-else tone="warning" title="未映射的业务说明"
      >原 action：{{ view.business.action }}。</IrisAlert
    >
    <p class="muted">{{ view.business.note }}</p>
    <p class="muted">{{ view.payloadNotice }}</p>
    <h3 class="detail-heading">防篡改元数据</h3>
    <RecordTable
      :records="[recordOf(view.tamper)]"
      :columns="columnsOf(view.tamper)"
    />
  </IrisCard>
</template>
