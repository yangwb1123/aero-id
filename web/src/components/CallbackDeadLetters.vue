<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, shallowRef, watch } from "vue";
import { IrisAlert, IrisButton, IrisCard } from "@iris-ui-kit/vue";
import type { AeroIdClient } from "../api/aeroId";
import { callbackReadID, type CallbackDelivery } from "../api/callbackDelivery";
import { AeroIdError } from "../api/transport";
import { useAccountScope } from "../hooks/accountContext";
import { useAsyncResource } from "../hooks/useAsyncResource";
import {
  refreshAfterAuthorizationError,
  useCapabilities,
  useRefreshCapabilities,
} from "../hooks/capabilityContext";
import type { JsonRecord, PageData } from "../types";
import CallbackDeliveryDetails from "./CallbackDeliveryDetails.vue";
import {
  callbackReadAvailable,
  callbackReplayAvailable,
} from "./callbackEligibility";
import { browserCommandContext } from "./commandEligibility";
import PageError from "./PageError.vue";
import PageLoading from "./PageLoading.vue";
import PagedRecordTable from "./PagedRecordTable.vue";

const props = defineProps<{
  client: AeroIdClient;
  busy: boolean;
  detailRevision: number;
}>();
const emit = defineEmits<{ replay: [delivery: CallbackDelivery] }>();
const accountScope = useAccountScope();
const capabilities = useCapabilities();
const refreshCapabilities = useRefreshCapabilities();
const scope = computed(() => accountScope?.());
const tenant = computed(() => browserCommandContext(scope.value)?.tenantID);
const eligible = computed(() =>
  callbackReadAvailable(capabilities?.(), scope.value),
);
const selected = shallowRef<{
  subscriptionID: string;
  deliveryID: string;
  eventID: string;
}>();
const selectionError = shallowRef<string>();
const detail = shallowRef<HTMLElement>();
let detailTrigger: HTMLElement | undefined;
let active = true;
let scopeGeneration = 0;

const resource = useAsyncResource<PageData<CallbackDelivery> | undefined>(
  (signal) => loadPage(undefined, signal),
);
watch(
  [scope, eligible, () => props.client],
  () => {
    scopeGeneration += 1;
    selected.value = undefined;
    detailTrigger = undefined;
    selectionError.value = undefined;
    resource.replace(undefined);
  },
  { flush: "sync" },
);
watch(
  () => props.detailRevision,
  () => {
    selected.value = undefined;
    detailTrigger = undefined;
  },
  { flush: "sync" },
);
onBeforeUnmount(() => {
  active = false;
});

async function loadPage(cursor: string | undefined, signal: AbortSignal) {
  const tenantID = tenant.value;
  if (!active || !eligible.value || !tenantID)
    throw new Error("当前 Callback 读取资格未确认。");
  const generation = scopeGeneration;
  try {
    const page = await props.client.callbacks.listDeadLetters(tenantID, {
      cursor,
      signal,
    });
    if (!active || signal.aborted || scopeGeneration !== generation)
      throw new Error("本次读取已结束。");
    if (
      page.items.some(
        (item) => item.tenant_id !== tenantID || item.status !== "dead_letter",
      )
    )
      throw new AeroIdError(
        0,
        "response.invalid",
        "死信投递页与请求范围不一致。",
      );
    return page;
  } catch (reason) {
    if (active && !signal.aborted && scopeGeneration === generation)
      refreshAfterAuthorizationError(reason, refreshCapabilities);
    throw deadLetterReadError(reason);
  }
}

function deadLetterReadError(reason: unknown): Error {
  if (reason instanceof AeroIdError) {
    if (reason.status === 401 || reason.status === 403)
      return new Error("当前身份或 Callback 读取权限未通过验证。");
    if (reason.code === "response.invalid")
      return new Error("死信投递页与请求范围不一致。");
  }
  return new Error("无法读取死信投递。请显式重试。");
}

function reload(): void {
  if (!active || !eligible.value || props.busy || resource.loading) return;
  selected.value = undefined;
  detailTrigger = undefined;
  selectionError.value = undefined;
  resource.reload();
}

function exactID(value: unknown): string | undefined {
  if (typeof value !== "string") return undefined;
  try {
    if (callbackReadID(value) === value) return value;
  } catch {
    return undefined;
  }
  return undefined;
}

function select(record: JsonRecord, event?: Event): void {
  if (
    !active ||
    !eligible.value ||
    props.busy ||
    resource.loading ||
    resource.error
  )
    return;
  if (record.tenant_id !== tenant.value || record.status !== "dead_letter")
    return;
  const subscriptionID = exactID(record.subscription_id);
  const deliveryID = exactID(record.id);
  const eventID = exactID(record.event_id);
  if (!subscriptionID || !deliveryID || !eventID) return;
  const target = { subscriptionID, deliveryID, eventID };
  selectionError.value = undefined;
  selected.value = target;
  detailTrigger =
    event?.currentTarget instanceof HTMLElement
      ? event.currentTarget
      : undefined;
  void nextTick(() => {
    if (active && eligible.value && selected.value === target)
      detail.value?.focus();
  });
}

function returnToList(): void {
  if (!active || !selected.value || props.busy) return;
  selected.value = undefined;
  const trigger = detailTrigger;
  detailTrigger = undefined;
  if (trigger?.isConnected) trigger.focus();
}

function replay(delivery: CallbackDelivery): void {
  const target = selected.value;
  if (!active || !eligible.value || props.busy || !target) return;
  if (
    delivery.subscription_id !== target.subscriptionID ||
    delivery.id !== target.deliveryID ||
    delivery.event_id !== target.eventID
  ) {
    selectionError.value =
      "投递详情与列表中的原标识不一致。请刷新死信投递列表。";
    selected.value = undefined;
    return;
  }
  if (!callbackReplayAvailable(delivery, capabilities?.(), scope.value)) return;
  emit("replay", delivery);
}
</script>

<template>
  <IrisCard variant="outline" data-callback-dead-letters>
    <template #header>我的 Callback 死信投递</template>
    <p>
      显示当前租户下自己订阅的死信元数据。请先查看原投递详情，再按当前状态决定是否提交重放预览。
    </p>
    <IrisAlert v-if="!eligible" tone="warning">
      当前 Callback 读取资格未确认。
    </IrisAlert>
    <template v-else>
      <IrisAlert v-if="selectionError" tone="danger">{{
        selectionError
      }}</IrisAlert>
      <IrisButton
        type="button"
        variant="outline"
        :disabled="busy || resource.loading"
        @click="reload"
        >刷新死信投递列表</IrisButton
      >
      <PageLoading v-if="resource.loading" />
      <PageError
        v-else-if="resource.error"
        :error="resource.error"
        :retry="busy ? undefined : reload"
      />
      <PagedRecordTable
        v-else-if="resource.data"
        :page="resource.data"
        :load-page="loadPage"
        :columns="[
          { key: 'subscription_id', label: '订阅 ID' },
          { key: 'id', label: 'Delivery ID' },
          { key: 'event_id', label: '原事件 ID' },
          { key: 'action', label: '动作' },
          { key: 'attempt', label: '已记录尝试' },
          { key: 'error_code', label: '脱敏原因' },
          { key: 'updated_at', label: '更新于', kind: 'date' },
        ]"
        empty="当前没有可见的死信投递"
      >
        <template #actions="{ record }">
          <IrisButton
            type="button"
            size="sm"
            variant="outline"
            :disabled="busy"
            @click="select(record, $event)"
            >查看死信投递详情</IrisButton
          >
        </template>
      </PagedRecordTable>
    </template>
  </IrisCard>
  <section
    v-if="eligible && selected"
    ref="detail"
    aria-label="死信投递详情"
    tabindex="-1"
    data-callback-dead-letter-detail
  >
    <IrisButton
      type="button"
      variant="ghost"
      :disabled="busy"
      @click="returnToList"
      >返回死信列表</IrisButton
    >
    <CallbackDeliveryDetails
      :key="`${selected.subscriptionID}:${selected.deliveryID}`"
      :client="client"
      :subscription-i-d="selected.subscriptionID"
      :delivery-i-d="selected.deliveryID"
      :busy="busy"
      @replay="replay"
    />
  </section>
</template>
