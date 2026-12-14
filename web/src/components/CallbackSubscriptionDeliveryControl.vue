<script setup lang="ts">
import {
  computed,
  nextTick,
  onBeforeUnmount,
  ref,
  shallowRef,
  watch,
} from "vue";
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
import { isCanonicalCallbackID } from "../api/callbackDelivery";
import {
  callbackDeliveryRevisionCanAdvance,
  type CallbackSubscriptionDeliveryState,
} from "../api/callbackDeliveryControl";
import { AeroIdError } from "../api/transport";
import { useAccountScope } from "../hooks/accountContext";
import {
  refreshAfterAuthorizationError,
  useCapabilities,
  useRefreshCapabilities,
} from "../hooks/capabilityContext";
import { callbackDeliveryControlAvailable } from "./callbackEligibility";

const props = defineProps<{
  client: AeroIdClient;
  subscriptionId: string;
  busy: boolean;
}>();
const accountScope = useAccountScope();
const capabilities = useCapabilities();
const refreshCapabilities = useRefreshCapabilities();
const scope = computed(() => accountScope?.());
const eligible = computed(
  () =>
    isCanonicalCallbackID(props.subscriptionId) &&
    callbackDeliveryControlAvailable(capabilities?.(), scope.value),
);
type Request = { controller: AbortController; kind: "read" | "write" };
const request = shallowRef<Request>();
const state = shallowRef<CallbackSubscriptionDeliveryState>();
const confirmation = shallowRef<CallbackSubscriptionDeliveryState>();
const error = ref<string>();
const actions = ref<HTMLElement>();
let active = true;
let focusRevision = 0;

const idle = computed(() => eligible.value && !props.busy && !request.value);
const canRead = computed(() => idle.value && !confirmation.value);
const versionCanAdvance = computed(() =>
  callbackDeliveryRevisionCanAdvance(state.value?.revision ?? ""),
);
const canChange = computed(() => canRead.value && versionCanAdvance.value);
const canConfirm = computed(
  () =>
    idle.value &&
    !!confirmation.value &&
    confirmation.value === state.value &&
    versionCanAdvance.value,
);

function clear(): void {
  focusRevision++;
  request.value?.controller.abort();
  request.value = undefined;
  state.value = undefined;
  confirmation.value = undefined;
  error.value = undefined;
}
watch(
  [scope, eligible, () => props.client, () => props.subscriptionId],
  clear,
  { flush: "sync" },
);
onBeforeUnmount(() => {
  active = false;
  clear();
});

function start(kind: Request["kind"]): Request {
  const pending = { kind, controller: new AbortController() };
  request.value = pending;
  state.value = undefined;
  error.value = undefined;
  return pending;
}

function current(pending: Request): boolean {
  return active && eligible.value && request.value === pending;
}

function message(reason: unknown, kind: Request["kind"]): string {
  if (reason instanceof AeroIdError) {
    if (reason.status === 401 || reason.status === 403)
      return "当前会话未获准控制投递。请重新读取此订阅的投递状态。";
    if (reason.status === 404) return "当前无法读取此订阅。请重新核对原订阅。";
    if (
      reason.status === 409 &&
      reason.code === "callback.delivery_control_conflict"
    )
      return "投递状态版本已变化。请重新读取此订阅的投递状态。";
  }
  return kind === "read"
    ? "无法读取此订阅的投递状态。请显式重试读取。"
    : "更新结果尚未确认。请先重新读取此订阅的投递状态。";
}

function failure(reason: unknown, pending: Request): void {
  if (!current(pending)) return;
  error.value = message(reason, pending.kind);
  refreshAfterAuthorizationError(reason, refreshCapabilities);
}

async function read(): Promise<void> {
  if (!active || !canRead.value) return;
  const pending = start("read");
  try {
    const result = await props.client.callbacks.getSubscriptionDeliveryState(
      props.subscriptionId,
      pending.controller.signal,
    );
    if (current(pending)) state.value = result;
  } catch (reason) {
    failure(reason, pending);
  } finally {
    if (current(pending)) request.value = undefined;
  }
}

function prepare(): void {
  if (active && canChange.value) confirmation.value = state.value;
}

function dismissConfirmation(): void {
  if (!confirmation.value) return;
  confirmation.value = undefined;
  const revision = ++focusRevision;
  void nextTick(() => {
    if (
      revision !== focusRevision ||
      !idle.value ||
      confirmation.value ||
      document.activeElement !== document.body
    )
      return;
    // The original trigger can disappear during PATCH. Prefer the current
    // toggle when available, otherwise return to the explicit state read.
    const available = actions.value?.querySelectorAll<HTMLButtonElement>(
      "button:not(:disabled)",
    );
    available?.[available.length - 1]?.focus();
  });
}

function closeConfirmation(open = false): void {
  if (!open && request.value?.kind !== "write") dismissConfirmation();
}

async function confirm(): Promise<void> {
  const original = confirmation.value;
  if (!active || !original || !canConfirm.value) return;
  const pending = start("write");
  try {
    const result = await props.client.callbacks.updateSubscriptionDeliveryState(
      original,
      !original.paused,
      pending.controller.signal,
    );
    if (current(pending)) state.value = result;
  } catch (reason) {
    failure(reason, pending);
  } finally {
    if (current(pending)) {
      request.value = undefined;
      dismissConfirmation();
    }
  }
}
</script>

<template>
  <section
    v-if="eligible"
    data-callback-delivery-control
    aria-label="订阅投递控制"
  >
    <IrisCard variant="outline">
      <template #header>订阅 {{ subscriptionId }} 的投递控制</template>
      <p>暂停会保留队列中的事件。已经获准发送的投递仍可能完成。</p>
      <IrisAlert
        v-if="error"
        tone="danger"
        role="alert"
        data-callback-delivery-control-error
      >
        {{ error }}
      </IrisAlert>
      <p
        v-if="state"
        role="status"
        :data-callback-delivery-control-status="
          state.paused ? 'paused' : 'active'
        "
      >
        {{ state.paused ? "已暂停" : "未暂停" }} · 版本
        <code>{{ state.revision }}</code>
      </p>
      <p v-if="state && !versionCanAdvance">此投递控制版本已达上限。</p>
      <div ref="actions" class="admin-filter-actions">
        <IrisButton
          type="button"
          variant="outline"
          :disabled="!canRead"
          :loading="request?.kind === 'read'"
          @click="void read()"
        >
          读取当前投递状态
        </IrisButton>
        <IrisButton
          v-if="state"
          type="button"
          variant="outline"
          :disabled="!canChange"
          @click="prepare"
        >
          {{ state.paused ? "恢复投递" : "暂停投递" }}
        </IrisButton>
      </div>
    </IrisCard>
    <IrisDialog :open="Boolean(confirmation)" @update:open="closeConfirmation">
      <IrisDialogContent v-if="confirmation">
        <IrisDialogTitle>{{
          confirmation.paused ? "恢复此订阅的投递" : "暂停此订阅的投递"
        }}</IrisDialogTitle>
        <IrisDialogDescription>
          订阅 <code>{{ confirmation.subscription_id }}</code> · 当前版本
          <code>{{ confirmation.revision }}</code
          >。 队列中的事件会保留，已经获准发送的投递仍可能完成。
        </IrisDialogDescription>
        <div class="dialog-actions">
          <IrisButton
            variant="ghost"
            :disabled="request?.kind === 'write'"
            @click="closeConfirmation()"
            >取消</IrisButton
          >
          <IrisButton
            :disabled="!canConfirm"
            :loading="request?.kind === 'write'"
            @click="void confirm()"
          >
            {{ confirmation.paused ? "确认恢复投递" : "确认暂停投递" }}
          </IrisButton>
        </div>
      </IrisDialogContent>
    </IrisDialog>
  </section>
</template>
