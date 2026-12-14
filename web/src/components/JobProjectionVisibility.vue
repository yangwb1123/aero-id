<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from "vue";
import { IrisAlert, IrisButton } from "@iris-ui-kit/vue";
import { accountDatasetLabels } from "../accountDatasets";
import { AeroIdError, type AeroIdClient } from "../api/aeroId";
import { capabilityAvailable } from "../api/capabilities";
import {
  projectionVisibilityCapability,
  type SyncProjectionVisibility,
} from "../api/syncProjectionVisibility";
import { isCanonicalTaskID } from "../api/taskStatus";
import { useAccountScope } from "../hooks/accountContext";
import {
  refreshAfterAuthorizationError,
  useCapabilities,
  useRefreshCapabilities,
} from "../hooks/capabilityContext";
import type { JsonRecord } from "../types";
import { sameCapabilityContext } from "./commandEligibility";
import { jobSourceLabels } from "./jobSummaryFields";

const props = defineProps<{
  client: AeroIdClient;
  jobId: string;
  job: JsonRecord;
}>();
const accountScope = useAccountScope();
const capabilities = useCapabilities();
const refreshCapabilities = useRefreshCapabilities();
const scope = computed(() => accountScope?.());
const eligible = computed(() => {
  const report = capabilities?.();
  return (
    isCanonicalTaskID(props.jobId) &&
    props.job.job_id === props.jobId &&
    (props.job.job_type === "sync" || props.job.job_type === "reconcile") &&
    sameCapabilityContext(report, scope.value) &&
    props.job.account_id === report?.account_id &&
    props.job.tenant_id === report?.tenant_id &&
    report?.capabilities.some(
      (item) =>
        item.name === projectionVisibilityCapability &&
        item.authorization_scope === "global",
    ) === true &&
    capabilityAvailable(report, [projectionVisibilityCapability])
  );
});
const request = shallowRef<AbortController>();
const observation = shallowRef<SyncProjectionVisibility>();
const error = ref<string>();
let mounted = true;

function clear(): void {
  request.value?.abort();
  request.value = undefined;
  observation.value = undefined;
  error.value = undefined;
}

watch(
  [
    scope,
    eligible,
    () => props.client,
    () => props.jobId,
    () => props.job.actor_uid,
    () => props.job.job_type,
  ],
  clear,
  { flush: "sync" },
);
onBeforeUnmount(() => {
  mounted = false;
  clear();
});

function current(controller: AbortController): boolean {
  return mounted && eligible.value && request.value === controller;
}

function observationError(reason: unknown): string {
  if (reason instanceof AeroIdError) {
    if (reason.code === "response.invalid") return "本地投影核对响应无效。";
    if (reason.status === 401 || reason.status === 403)
      return "当前会话未获准核对本地投影。";
    if (reason.status === 404) return "此任务当前无法核对本地投影。";
  }
  return "暂时无法核对本地投影，请重试。";
}

async function observe(): Promise<void> {
  if (!mounted || !eligible.value || request.value) return;
  const controller = new AbortController();
  request.value = controller;
  observation.value = undefined;
  error.value = undefined;
  try {
    const result = await props.client.getSyncProjectionVisibility(
      props.jobId,
      controller.signal,
    );
    if (current(controller)) observation.value = result;
  } catch (reason) {
    if (!current(controller)) return;
    error.value = observationError(reason);
    refreshAfterAuthorizationError(reason, refreshCapabilities);
  } finally {
    if (current(controller)) request.value = undefined;
  }
}

const stateLabels = {
  current: "与原写入记录一致",
  changed: "与原写入记录不同",
  missing: "当前缺少本地投影",
};
</script>

<template>
  <section
    v-if="eligible"
    class="job-projection-visibility"
    data-job-projection-visibility
    aria-label="本地投影观察"
    :aria-busy="Boolean(request)"
  >
    <h3>本地投影观察</h3>
    <p>比较同一区域单元内当前投影与原任务记录的写入。</p>
    <IrisButton
      size="sm"
      variant="outline"
      :loading="Boolean(request)"
      :disabled="Boolean(request)"
      @click="void observe()"
      >核对当前本地投影</IrisButton
    >
    <IrisAlert
      v-if="error"
      role="alert"
      tone="danger"
      data-job-projection-visibility-error
    >
      {{ error }}
    </IrisAlert>
    <div
      v-if="observation"
      role="status"
      :data-job-projection-visibility-status="observation.status"
    >
      <p>
        观察时间
        <time :datetime="observation.observed_at">{{
          observation.observed_at
        }}</time>
      </p>
      <p v-if="observation.status === 'unverified'">
        未核验，当前没有可供核对的本地写入证据。
      </p>
      <ul v-else>
        <li
          v-for="item in observation.items"
          :key="item.dataset"
          :data-projection-dataset="item.dataset"
        >
          {{ jobSourceLabels[item.source] }} ·
          {{ accountDatasetLabels[item.dataset] }} · 第
          {{ item.execution_attempt }} 次执行 · {{ stateLabels[item.state] }}
        </li>
      </ul>
    </div>
  </section>
</template>

<style scoped>
.job-projection-visibility {
  display: grid;
  justify-items: start;
  gap: var(--iris-spacing-2, 0.5rem);
  margin-block: var(--iris-spacing-4, 1rem);
}
.job-projection-visibility :where(h3, p, ul) {
  margin: 0;
}
</style>
