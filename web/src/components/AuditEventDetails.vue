<script setup lang="ts">
import { computed } from "vue";
import { IrisAlert, IrisButton, IrisCard } from "@iris-ui-kit/vue";
import type { AeroIdClient } from "../api/aeroId";
import type { JsonRecord } from "../types";
import AuditChainVerification from "./AuditChainVerification.vue";
import RecordTable from "./RecordTable.vue";
import { auditEventView, type AuditDisplayField } from "./auditFactSummary";
import type { RecordColumn } from "./table";
const props = defineProps<{ client: AeroIdClient; event: JsonRecord }>();
const emit = defineEmits<{ close: [] }>();
const view = computed(() => auditEventView(props.event));
function recordOf(fields: AuditDisplayField[]): JsonRecord {
  return Object.fromEntries(fields.map(({ key, value }) => [key, value]));
}
function columnsOf(fields: AuditDisplayField[]): RecordColumn[] {
  return fields.map(({ key, label }) => ({ key, label }));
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
      </div>
    </template>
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
    <AuditChainVerification :client="client" :event="event" />
  </IrisCard>
</template>
