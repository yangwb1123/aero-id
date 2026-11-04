<script setup lang="ts">
import { computed } from "vue";
import {
  IrisAlert,
  IrisButton,
  IrisCard,
  IrisDialog,
  IrisDialogContent,
  IrisDialogDescription,
  IrisDialogTitle,
} from "@iris-ui-kit/vue";
import type { AeroIdClient } from "../api/aeroId";
import type { JsonRecord } from "../types";
import { taskHref } from "../router";
import { useAuditExportContinuation } from "../hooks/useAuditExportContinuation";

const props = defineProps<{
  client: AeroIdClient;
  parentID: string;
  parent?: JsonRecord;
  readable: boolean;
  blocked: boolean;
}>();
const emit = defineEmits<{ busy: [value: boolean] }>();
const flow = useAuditExportContinuation({
  client: () => props.client,
  parentID: () => props.parentID,
  parent: () => props.parent,
  readable: () => props.readable,
  blocked: () => props.blocked,
  onBusy: (value) => emit("busy", value),
});
const {
  pointer,
  verified,
  storageBlocked,
  busy,
  dialog,
  confirmation,
  notice,
  outcome,
  canCreate,
  canRecover,
  guidance,
  open,
  create,
  recover,
} = flow;
const visible = computed(
  () => props.parent?.job_type === "audit_export" || Boolean(pointer.value),
);
</script>
<template>
  <section
    v-if="visible"
    data-audit-continuation
    :data-outcome="outcome"
    aria-label="审计导出下一窗口"
  >
    <IrisCard variant="outline">
      <template #header>审计导出 · 下一有界窗口</template>
      <p>
        原父任务：<code>{{ parentID }}</code>
      </p>
      <p>
        仅从原父服务端私有续窗位置导出下一有界窗口（最多100,000条事实，仍受字节/期限预算限制），不是完整历史或任意时间范围。
        不重生成原制品、不重新 Put、不延长原
        TTL，也不自动续批。原制品到期或消费不证明来源无后续窗口。
      </p>
      <IrisAlert
        v-if="notice"
        :tone="outcome === 'verified' ? 'info' : 'warning'"
        role="status"
        >{{ notice }}</IrisAlert
      >
      <p
        v-if="!canCreate && !pointer && !storageBlocked"
        data-audit-continuation-guidance
      >
        {{ guidance }}
      </p>
      <p v-if="pointer" data-audit-continuation-pointer>
        原父/稳定原键指针已保留；{{
          pointer.childID
            ? `已知 child：${pointer.childID}，只 GET 此 ID。`
            : "child 未知；仅显式扫描原 actor/tenant 的任务列表。"
        }}
        刷新、返回、撤权或取消 GET 不是回滚，不能据此重发。
      </p>
      <p>
        未知恢复每次最多3页 / 150条（原每页50条、原 opaque
        cursor，总读取预算15秒）；未找到/未覆盖不证明未创建。不把本地锁或通用
        HTTP 缓存当作唯一幂等保证；后端原父 durable key 最终去重。
      </p>
      <div class="continuation-actions">
        <IrisButton
          v-if="canCreate"
          data-audit-continuation-open
          :disabled="busy"
          @click="open"
          >导出下一有界窗口</IrisButton
        >
        <IrisButton
          v-if="pointer || storageBlocked"
          data-audit-continuation-recover
          variant="outline"
          :disabled="!canRecover"
          :loading="busy"
          @click="void recover()"
          >仅 GET 核实原续窗</IrisButton
        >
        <a
          v-if="verified"
          data-audit-continuation-child
          :href="taskHref('jobs', verified.id)"
          >查看下一窗口原任务详情</a
        >
      </div>
      <p v-if="verified">
        已核实任务状态：{{
          verified.status
        }}。新窗口的结果、审计与一次性下载仍使用原任务详情和后端当前授权，不跟随创建响应的
        download_url。
      </p>
    </IrisCard>
    <IrisDialog
      :open="dialog"
      @update:open="(value) => !busy && (dialog = value)"
    >
      <IrisDialogContent>
        <IrisDialogTitle>确认导出下一有界窗口</IrisDialogTitle>
        <IrisDialogDescription
          >只提交下列原父 UUID
          与稳定派生业务键。此操作创建下一窗口，不恢复旧制品、不续
          TTL、不自动继续。服务端仍复核当前
          caller/tenant/client/account/home、原发起者、lease/fence/事务审计与来源
          ACL。</IrisDialogDescription
        >
        <p class="continuation-parent">
          <code>{{ parentID }}</code>
        </p>
        <label class="continuation-confirm"
          >输入精确原父任务 UUID（不忽略空白/大小写）
          <input
            v-model="confirmation"
            data-audit-continuation-confirm
            autocomplete="off"
            spellcheck="false"
            :disabled="busy"
          />
        </label>
        <IrisAlert v-if="!canCreate && !busy" tone="warning"
          >当前读取/权限/范围未确认或原指针已保留；只能关闭并 GET
          核实，不重新创建。</IrisAlert
        >
        <IrisAlert v-if="notice" tone="warning">{{ notice }}</IrisAlert>
        <div class="continuation-actions">
          <IrisButton variant="ghost" :disabled="busy" @click="dialog = false"
            >取消</IrisButton
          >
          <IrisButton
            data-audit-continuation-submit
            :loading="busy"
            :disabled="!canCreate || confirmation !== parentID"
            @click="void create()"
            >确认创建下一窗口</IrisButton
          >
        </div>
      </IrisDialogContent>
    </IrisDialog>
  </section>
</template>
<style scoped>
[data-audit-continuation] {
  min-width: 0;
  margin-block: 20px;
  overflow-wrap: anywhere;
}
.continuation-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  align-items: center;
  margin-block: 16px;
}
.continuation-confirm {
  display: grid;
  gap: 8px;
  margin-block: 16px;
}
.continuation-confirm input {
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  font: inherit;
  padding: 10px;
}
.continuation-parent {
  overflow-wrap: anywhere;
}
</style>
