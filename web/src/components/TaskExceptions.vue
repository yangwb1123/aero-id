<script setup lang="ts">
import {
  computed,
  onBeforeUnmount,
  reactive,
  ref,
  shallowRef,
  watch,
} from "vue";
import {
  IrisAlert,
  IrisButton,
  IrisFormField,
  IrisInput,
  IrisSelect,
} from "@iris-ui-kit/vue";
import type { AeroIdClient } from "../api/aeroId";
import { capabilityAvailable } from "../api/capabilities";
import {
  taskExceptionBounds,
  taskExceptionMatches,
  type TaskException,
  type TaskExceptionClass,
  type TaskExceptionKind,
  type TaskExceptionWindow,
} from "../api/taskExceptions";
import { AeroIdError } from "../api/transport";
import { useAccountScope } from "../hooks/accountContext";
import { useAsyncResource } from "../hooks/useAsyncResource";
import { useCapabilities } from "../hooks/capabilityContext";
import type { JsonRecord, PageData } from "../types";
import { sameCapabilityContext } from "./commandEligibility";
import PagedRecordTable from "./PagedRecordTable.vue";
import PageError from "./PageError.vue";
import PageLoading from "./PageLoading.vue";

const props = defineProps<{ client: AeroIdClient; kind: TaskExceptionKind }>();
const emit = defineEmits<{ open: [id: string] }>();
const accountScope = useAccountScope();
const capabilities = useCapabilities();
const scope = computed(() => accountScope?.());
const eligible = computed(() => {
  const report = capabilities?.();
  return (
    sameCapabilityContext(report, scope.value) &&
    capabilityAvailable(report, ["account.self.read"])
  );
});
const panel = ref<HTMLDetailsElement>();
const expanded = ref(false);
const draft = reactive<TaskExceptionWindow>({ from: "", to: "" });
const exceptionClass = ref<TaskExceptionClass>("unknown");
const classLabels: Record<TaskExceptionClass, string> = {
  unknown: "结果未知",
  authorization_blocked: "授权阻断",
};
const classItems = Object.entries(classLabels).map(([value, label]) => ({
  value,
  label,
}));
const invalidWindow = ref<string>();
const dense = ref(false);
const applied = shallowRef<{
  window: TaskExceptionWindow;
  scope: string;
  kind: TaskExceptionKind;
  exceptionClass: TaskExceptionClass;
}>();
let mounted = true;

const resource = useAsyncResource<PageData<TaskException> | undefined>(
  (signal) => {
    const selection = applied.value;
    if (!selection || !current(selection, signal))
      return Promise.resolve(undefined);
    return read(selection, undefined, signal);
  },
);

function current(
  selection: NonNullable<typeof applied.value>,
  signal?: AbortSignal,
): boolean {
  return (
    mounted &&
    panel.value?.open === true &&
    eligible.value &&
    applied.value === selection &&
    scope.value === selection.scope &&
    props.kind === selection.kind &&
    exceptionClass.value === selection.exceptionClass &&
    !dense.value &&
    !signal?.aborted
  );
}

function clearQuery(): void {
  applied.value = undefined;
  invalidWindow.value = undefined;
  dense.value = false;
  resource.replace(undefined);
}

watch(
  [scope, () => props.client, () => props.kind],
  () => {
    clearQuery();
    draft.from = "";
    draft.to = "";
    exceptionClass.value = "unknown";
  },
  { flush: "sync" },
);
watch(exceptionClass, clearQuery, { flush: "sync" });
watch(
  eligible,
  (allowed) => {
    if (!allowed) clearQuery();
  },
  { flush: "sync" },
);
onBeforeUnmount(() => {
  mounted = false;
});

function toggle(): void {
  if (!mounted) return;
  expanded.value = panel.value?.open === true;
  if (!expanded.value) clearQuery();
}

function submit(): void {
  const originalScope = scope.value;
  if (!mounted || !eligible.value || !panel.value?.open || !originalScope)
    return;
  const window = { ...draft };
  const bounds = taskExceptionBounds(window);
  invalidWindow.value = typeof bounds === "string" ? bounds : undefined;
  if (invalidWindow.value) return;
  if (
    resource.loading &&
    applied.value?.window.from === window.from &&
    applied.value.window.to === window.to
  )
    return;
  dense.value = false;
  resource.replace(undefined);
  applied.value = {
    window,
    scope: originalScope,
    kind: props.kind,
    exceptionClass: exceptionClass.value,
  };
  resource.reload();
}

async function read(
  selection: NonNullable<typeof applied.value>,
  cursor: string | undefined,
  signal: AbortSignal,
): Promise<PageData<TaskException>> {
  try {
    const page = await props.client.listTaskExceptions(
      selection.kind,
      selection.window,
      cursor,
      signal,
      selection.exceptionClass,
    );
    if (!current(selection, signal)) throw new Error("待对账任务读取已结束。");
    return page;
  } catch (error) {
    if (current(selection, signal) && error instanceof AeroIdError) {
      if (
        error.status === 400 &&
        error.code === "task_exceptions.window_too_dense"
      ) {
        dense.value = true;
        resource.replace(undefined);
      } else if (error.code === "response.invalid") {
        throw new Error("待对账任务响应格式或范围无效。", { cause: error });
      } else if (error.status === 401 || error.status === 403) {
        throw new Error("当前会话未获准读取待对账任务。", { cause: error });
      }
    }
    throw new Error("暂时无法读取待对账任务，请重试本次范围。", {
      cause: error,
    });
  }
}

function loadMore(
  cursor: string,
  signal: AbortSignal,
): Promise<PageData<TaskException>> {
  const selection = applied.value;
  if (!selection || !current(selection, signal))
    return Promise.reject(new Error("待对账任务读取已结束。"));
  return read(selection, cursor, signal);
}

function retry(): void {
  const selection = applied.value;
  if (selection && current(selection) && !resource.loading) resource.reload();
}

function openTask(record: JsonRecord): void {
  const selection = applied.value;
  if (
    selection &&
    current(selection) &&
    resource.data &&
    taskExceptionMatches(record, selection.kind, selection.exceptionClass)
  )
    emit("open", record.id);
}
</script>

<template>
  <details
    ref="panel"
    class="task-exceptions"
    data-task-exceptions
    @toggle="toggle"
  >
    <summary>待对账任务</summary>
    <div v-if="expanded" class="task-exceptions-content">
      <p v-if="kind === 'operation'">
        查询当前会话发起且结果未知或因授权受阻的操作。时段按创建时间筛选，开始包含，结束不包含。
      </p>
      <p v-else>
        查询当前会话发起且结果未知的任务。时段按创建时间筛选，开始包含，结束不包含。
      </p>
      <IrisAlert v-if="!eligible" tone="warning">
        当前账户读取资格未确认。
      </IrisAlert>
      <form class="task-exceptions-form" @submit.prevent="submit">
        <IrisFormField v-if="kind === 'operation'" label="异常类别">
          <IrisSelect
            v-model="exceptionClass"
            :items="classItems"
            :disabled="!eligible"
            data-task-exceptions-class
          />
        </IrisFormField>
        <IrisFormField label="开始时间（包含）">
          <IrisInput
            v-model="draft.from"
            type="text"
            data-task-exceptions-from
            placeholder="2026-10-21T00:00:00Z"
            :disabled="!eligible"
          />
        </IrisFormField>
        <IrisFormField label="结束时间（不包含）">
          <IrisInput
            v-model="draft.to"
            type="text"
            data-task-exceptions-to
            placeholder="2026-10-22T00:00:00Z"
            :disabled="!eligible"
          />
        </IrisFormField>
        <p class="task-exceptions-hint">
          两端都必填。输入带秒和时区的 RFC3339，时段最长 24 小时。
        </p>
        <div class="admin-filter-actions">
          <IrisButton type="submit" :disabled="!eligible"
            >查询待对账任务</IrisButton
          >
        </div>
      </form>
      <IrisAlert
        v-if="invalidWindow"
        tone="danger"
        data-task-exceptions-invalid
      >
        {{ invalidWindow }} 未发送查询。
      </IrisAlert>
      <template v-if="eligible && applied">
        <p
          data-task-exceptions-applied
          :data-task-exceptions-applied-class="applied.exceptionClass"
        >
          已提交时段 {{ applied.window.from }} 至 {{ applied.window.to
          }}<span v-if="kind === 'operation'"
            >，类别为{{ classLabels[applied.exceptionClass] }}</span
          >。
        </p>
        <IrisAlert v-if="dense" tone="warning" data-task-exceptions-dense>
          这个时段的任务过多。请缩小时段后重新查询。
        </IrisAlert>
        <PageLoading v-else-if="resource.loading" />
        <PageError
          v-else-if="resource.error"
          :error="resource.error"
          :retry="retry"
        />
        <div
          v-else-if="resource.data"
          class="task-exceptions-table"
          role="region"
          aria-label="待对账任务列表（可横向滚动）"
          tabindex="0"
        >
          <PagedRecordTable
            :page="resource.data"
            :load-page="loadMore"
            :columns="[
              {
                key: 'id',
                label: kind === 'operation' ? '操作 ID' : '任务 ID',
              },
              { key: 'status', label: '本地状态', kind: 'status' },
              ...(applied.exceptionClass === 'authorization_blocked'
                ? [{ key: 'error_code', label: '授权错误码' }]
                : []),
              { key: 'created_at', label: '创建时间', kind: 'date' },
              { key: 'updated_at', label: '更新时间', kind: 'date' },
            ]"
            :empty="
              applied.exceptionClass === 'authorization_blocked'
                ? '本次时段内没有可见的授权阻断操作'
                : '本次时段内没有可见的待对账任务'
            "
          >
            <template #actions="{ record }">
              <IrisButton
                type="button"
                size="sm"
                variant="ghost"
                @click="openTask(record)"
                >{{
                  kind === "operation" ? "查看原操作" : "查看原任务"
                }}</IrisButton
              >
            </template>
          </PagedRecordTable>
        </div>
      </template>
    </div>
  </details>
</template>

<style scoped>
.task-exceptions > summary {
  cursor: pointer;
  font-weight: 600;
}
.task-exceptions-content {
  display: grid;
  gap: 0.75rem;
  margin-block-start: 0.75rem;
  min-width: 0;
}
.task-exceptions-content p {
  margin: 0;
  overflow-wrap: anywhere;
}
.task-exceptions-form {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 15rem), 1fr));
  gap: 0.75rem;
}
.task-exceptions-hint,
.task-exceptions-form .admin-filter-actions {
  grid-column: 1 / -1;
}
.task-exceptions-table {
  min-width: 0;
  overflow-x: auto;
}
.task-exceptions-table :deep(.table-scroll) {
  overflow: visible;
}
</style>
