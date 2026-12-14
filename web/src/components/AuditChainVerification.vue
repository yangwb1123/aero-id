<script setup lang="ts">
import {
  computed,
  nextTick,
  onBeforeUnmount,
  ref,
  shallowRef,
  watch,
} from "vue";
import { IrisAlert, IrisButton } from "@iris-ui-kit/vue";
import type { AeroIdClient } from "../api/aeroId";
import {
  auditVerificationPartition,
  auditVerificationSelector,
  type AuditVerificationPage,
} from "../api/auditVerification";
import { capabilityAvailable } from "../api/capabilities";
import { AeroIdError } from "../api/transport";
import { useAccountScope } from "../hooks/accountContext";
import { useCapabilities } from "../hooks/capabilityContext";
import type { CapabilityReport, JsonRecord } from "../types";
import {
  browserCommandContext,
  sameCapabilityContext,
} from "./commandEligibility";

const props = defineProps<{ client: AeroIdClient; event: JsonRecord }>();
const capabilities = useCapabilities();
const accountScope = useAccountScope();
const scope = computed(() => accountScope?.());
const report = computed(() => capabilities?.());
const allowed = computed(
  () =>
    sameCapabilityContext(report.value, scope.value) &&
    report.value?.capabilities.find((item) => item.name === "audit.read")
      ?.authorization_scope === "global" &&
    capabilityAvailable(report.value, ["audit.read"]),
);
const selector = computed(() => {
  const tenantID = browserCommandContext(scope.value)?.tenantID;
  const source = props.event.source;
  if (!tenantID || props.event.tenant_id !== tenantID) return undefined;
  const partition = auditVerificationPartition(
    props.event.partition_key,
    tenantID,
  );
  if (!auditVerificationSelector(source, 128) || !partition) return undefined;
  return { source, partition, tenantID };
});

interface VerificationFailure {
  message: string;
  next: "retry" | "restart" | "refresh";
}

const failures: Record<string, VerificationFailure | undefined> = {
  "audit.chain_invalid": {
    message: "服务端发现固定链头内的链不完整或校验不一致。核验未通过。",
    next: "restart",
  },
  "audit.verification_cursor_invalid": {
    message: "本次续页游标已过期或失效。请从第一页重新核验。",
    next: "restart",
  },
  "audit.verification_input_invalid": {
    message: "来源或分区参数无效。请重新核对原事实。",
    next: "restart",
  },
  "audit.verification_budget_exceeded": {
    message: "服务端未能在单页读取预算内核验。当前分区的核验未完成。",
    next: "retry",
  },
  "audit.authorization_unavailable": {
    message: "当前审计授权服务暂不可用。核验未取得新进度。",
    next: "retry",
  },
  "audit.ingest_failed": {
    message: "本次读取审计未获确认。服务端未提供可采用的核验证据。",
    next: "retry",
  },
  "response.invalid": {
    message:
      "核验响应无效或与原范围、固定链头或进度不一致。请从第一页重新核验。",
    next: "restart",
  },
};

const page = shallowRef<AuditVerificationPage>();
const failure = shallowRef<VerificationFailure>();
const deniedReport = shallowRef<CapabilityReport>();
const request = shallowRef<AbortController>();
const paused = ref(false);
const announcement = ref<HTMLElement>();
const actions = ref<HTMLElement>();
let mounted = true;

const mustRefresh = computed(
  () => deniedReport.value !== undefined && deniedReport.value === report.value,
);
const ready = computed(
  () => allowed.value && Boolean(selector.value) && !mustRefresh.value,
);
const status = computed(() => {
  if (!allowed.value || !selector.value) return "unavailable";
  if (request.value) return "loading";
  if (failure.value) return "error";
  if (paused.value) return "paused";
  return page.value?.status ?? "idle";
});
const canContinue = computed(
  () => page.value?.status === "in_progress" && !failure.value,
);

function stopWaiting(): void {
  const active = request.value;
  if (!active) return;
  request.value = undefined;
  paused.value = true;
  active.abort();
}

function reset(): void {
  stopWaiting();
  paused.value = false;
  page.value = undefined;
  failure.value = undefined;
  deniedReport.value = undefined;
}

watch([scope, selector, () => props.client, () => props.event], reset, {
  flush: "sync",
});
watch(
  report,
  (current) => {
    if (!current) stopWaiting();
    else if (!allowed.value) reset();
  },
  { flush: "sync" },
);
watch(status, () => {
  if (!actions.value?.contains(document.activeElement)) return;
  void nextTick(() => {
    if (!mounted || document.activeElement !== document.body) return;
    const target = actions.value?.querySelector("button") ?? announcement.value;
    target?.focus();
  });
});
onBeforeUnmount(() => {
  mounted = false;
  reset();
});

function recordFailure(reason: unknown): void {
  if (reason instanceof AeroIdError) {
    if (reason.status === 401 || reason.status === 403) {
      deniedReport.value = report.value;
      failure.value = {
        message: "当前身份或审计读取权限未通过验证。请刷新会话能力后重新核验。",
        next: "refresh",
      };
    } else if (Object.hasOwn(failures, reason.code)) {
      failure.value = failures[reason.code];
    }
  }
  failure.value ??= {
    message: "暂时无法核验本页。可以显式重试原请求。",
    next: "retry",
  };
  if (failure.value.next !== "retry") page.value = undefined;
}

async function read(action: "start" | "continue" | "retry"): Promise<void> {
  const first = selector.value;
  if (!mounted || !ready.value || !first || request.value) return;
  const previous = action === "start" ? undefined : page.value;
  if (action === "continue" && !canContinue.value) return;
  if (action === "retry" && failure.value?.next !== "retry") return;
  const controller = new AbortController();
  page.value = previous;
  failure.value = undefined;
  paused.value = false;
  request.value = controller;
  try {
    const result = await props.client.verifyAuditChainPage(
      previous ? { previous } : first,
      controller.signal,
    );
    if (request.value === controller) page.value = result;
  } catch (reason) {
    if (request.value === controller) recordFailure(reason);
  } finally {
    if (request.value === controller) request.value = undefined;
  }
}
</script>

<template>
  <section data-audit-verification class="audit-chain-verification">
    <h3 class="detail-heading">所属分区链核验</h3>
    <p class="muted">
      核验范围以首页捕获的链头为准。每页检查当前权限并记录读取审计。通过表示本次固定范围内的核验结果，外部锚定和保留状态另行核对。
    </p>
    <div
      ref="announcement"
      aria-live="polite"
      tabindex="-1"
      :data-audit-verification-status="status"
    >
      <p v-if="!allowed">当前审计读取资格未确认。</p>
      <p v-else-if="!selector">
        此事实缺少与当前租户匹配的来源或分区，无法发起核验。
      </p>
      <IrisAlert v-else-if="failure" tone="danger" title="审计链验证失败">
        {{ failure.message }}
      </IrisAlert>
      <p v-else-if="status === 'loading'">正在核验本页……</p>
      <p v-else-if="status === 'paused'">
        本次等待读取已结束。服务端可能已经记录本次读取。可显式重读原页。
      </p>
      <IrisAlert
        v-else-if="status === 'verified'"
        tone="success"
        title="审计链验证通过"
      >
        已核验 {{ page?.source }} / {{ page?.partition }} 至固定链头。
      </IrisAlert>
      <IrisAlert
        v-else-if="status === 'empty'"
        tone="info"
        title="分区没有可核验记录"
      >
        本次所选范围为空，尚无链完整性的核验证据。
      </IrisAlert>
      <p v-else-if="status === 'in_progress'">
        已完成本页。请继续核验至固定链头。
      </p>
    </div>
    <template v-if="allowed && selector">
      <template v-if="page && !page.empty">
        <p data-audit-verification-progress>
          固定链头序号 <code>{{ page.head.chain_sequence }}</code
          >。累计核验 <code>{{ page.verified_count }}</code> 条。
          最近完成页从序号 <code>{{ page.page_start_sequence }}</code> 开始，
          核验 <code>{{ page.page_count }}</code> 条。
        </p>
        <details>
          <summary>固定链头证据</summary>
          <dl class="chain-head-evidence">
            <dt>记录 ID</dt>
            <dd>
              <code>{{ page.head.id }}</code>
            </dd>
            <dt>记录哈希</dt>
            <dd>
              <code>{{ page.head.record_hash }}</code>
            </dd>
            <dt>签名版本</dt>
            <dd>
              <code>{{ page.head.signature_version }}</code>
            </dd>
          </dl>
        </details>
      </template>
      <div ref="actions" class="detail-actions">
        <IrisButton
          v-if="request"
          type="button"
          size="sm"
          variant="outline"
          @click="stopWaiting"
          >停止等待</IrisButton
        >
        <template v-else-if="ready">
          <IrisButton
            v-if="canContinue"
            type="button"
            size="sm"
            variant="outline"
            @click="read('continue')"
            >核验下一页</IrisButton
          >
          <IrisButton
            v-if="failure?.next === 'retry'"
            type="button"
            size="sm"
            variant="outline"
            @click="read('retry')"
            >重试本页</IrisButton
          >
          <IrisButton
            type="button"
            size="sm"
            variant="outline"
            @click="read('start')"
            >{{
              status === "idle" ? "验证所属分区链" : "从第一页重新核验"
            }}</IrisButton
          >
        </template>
      </div>
    </template>
  </section>
</template>

<style scoped>
.audit-chain-verification {
  display: grid;
  gap: 0.5rem;
  min-width: 0;
  overflow-wrap: anywhere;
}
.audit-chain-verification p,
.chain-head-evidence dd {
  margin: 0;
}
.chain-head-evidence dt {
  margin-top: 0.5rem;
}
</style>
