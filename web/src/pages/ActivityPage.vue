<script setup lang="ts">
import {
  computed,
  onBeforeUnmount,
  onMounted,
  ref,
  shallowRef,
  watch,
} from "vue";
import { IrisAlert, IrisButton, IrisCard } from "@iris-ui-kit/vue";
import type { AeroIdClient } from "../api/aeroId";
import type { ActivityPageData } from "../api/activityPage";
import { capabilityAvailable } from "../api/capabilities";
import ActivityReadSummary from "../components/ActivityReadSummary.vue";
import PageError from "../components/PageError.vue";
import PageHeader from "../components/PageHeader.vue";
import PageLoading from "../components/PageLoading.vue";
import RecordTable from "../components/RecordTable.vue";
import { mergePage } from "../components/table";
import { useAccountScope } from "../hooks/accountContext";
import { useCapabilities } from "../hooks/capabilityContext";

const props = defineProps<{ client: AeroIdClient }>();
const accountScope = useAccountScope();
const capabilities = useCapabilities();
const report = computed(() => capabilities?.());
const canRead = computed(() =>
  capabilityAvailable(report.value, ["account.self.read"]),
);
const scope = computed(() =>
  JSON.stringify([
    accountScope?.(),
    report.value?.issuer,
    report.value?.client_id,
    report.value?.tenant_id,
    report.value?.account_id,
    report.value?.home_region,
  ]),
);
const pages = shallowRef<ActivityPageData[]>([]);
const rows = computed(() => pages.value.flatMap((page) => page.items));
const nextCursor = computed(() => pages.value.at(-1)?.nextCursor);
const loading = ref(false);
const error = shallowRef<Error>();
const contextChanged = ref(false);
const consumedCursors = new Set<string>();
let active = true;
let generation = 0;
let request: AbortController | undefined;
let attemptedCursor: string | undefined;

function cancelRead(): void {
  generation += 1;
  request?.abort();
  request = undefined;
  loading.value = false;
}
function invalidate(): void {
  cancelRead();
  pages.value = [];
  consumedCursors.clear();
  error.value = undefined;
  attemptedCursor = undefined;
  contextChanged.value = true;
}
watch([() => props.client, scope, canRead], invalidate, { flush: "sync" });
onBeforeUnmount(() => {
  active = false;
  cancelRead();
});

async function read(cursor?: string): Promise<void> {
  if (!active || !canRead.value) return;
  cancelRead();
  const current = generation;
  const client = props.client;
  const submittedScope = scope.value;
  const controller = new AbortController();
  request = controller;
  attemptedCursor = cursor;
  loading.value = true;
  error.value = undefined;
  contextChanged.value = false;
  const stillCurrent = () =>
    active &&
    current === generation &&
    !controller.signal.aborted &&
    client === props.client &&
    submittedScope === scope.value &&
    canRead.value;
  try {
    const page = await client.listActivity(cursor, controller.signal);
    if (!stillCurrent()) return;
    if (cursor) {
      mergePage(
        { items: rows.value, nextCursor: nextCursor.value },
        page,
        cursor,
        consumedCursors,
      );
      consumedCursors.add(cursor);
      pages.value = [...pages.value, page];
    } else {
      pages.value = [page];
      consumedCursors.clear();
    }
  } catch (reason) {
    if (!stillCurrent()) return;
    error.value = reason instanceof Error ? reason : new Error("活动读取失败");
  } finally {
    if (stillCurrent()) {
      loading.value = false;
      request = undefined;
    }
  }
}
function retry(): void {
  if (loading.value || !error.value) return;
  void read(attemptedCursor);
}
function loadMore(): void {
  if (loading.value || error.value || !nextCursor.value) return;
  void read(nextCursor.value);
}
onMounted(() => void read());
</script>

<template>
  <section data-activity-page>
    <PageHeader
      title="近期活动"
      description="来自本地脱敏活动投影，不读取消息正文或对象内容。"
    >
      <template #actions>
        <IrisButton
          type="button"
          variant="outline"
          :disabled="!canRead"
          @click="void read()"
          >刷新本地活动</IrisButton
        >
      </template>
    </PageHeader>
    <p class="activity-boundary">
      刷新只 GET 原
      /me/activity，每页最多50项；不自动同步或调用来源。列表只代表本次可见的本地查询，不是完整历史或来源总数。取消读取或关闭页面不是回滚。
    </p>
    <IrisAlert v-if="!canRead" tone="warning" title="当前读取资格未确认"
      >不会继续查询或用菜单、角色、历史活动代替当前许可。</IrisAlert
    >
    <IrisAlert v-else-if="contextChanged" tone="warning" title="读取范围已变化"
      >旧读取已取消且结果已移除；请显式刷新当前账户的本地活动。</IrisAlert
    >
    <PageLoading v-if="loading" />
    <PageError v-if="error && canRead" :error="error" :retry="retry" />
    <p v-if="pages.length && (loading || error)">
      保留上次已查看的页面与原游标；旧页面状态不代表这次读取成功或当前来源新鲜。
    </p>
    <IrisCard v-if="pages.length && canRead" variant="outline">
      <div aria-live="polite" data-activity-read-status>
        <ActivityReadSummary
          v-for="(page, index) in pages"
          :key="index"
          :page="page"
          :page-number="index + 1"
        />
        <p>已查看 {{ rows.length }} 条本地活动；不是来源总数。</p>
        <p v-if="pages.at(-1)?.items.length === 0" data-activity-empty>
          本次成功读取的页未返回活动；不证明来源全量为空、没有发生事件或完整历史为空。
        </p>
      </div>
      <div
        v-if="rows.length"
        class="activity-table"
        role="region"
        aria-label="本地活动表格，可横向滚动"
        tabindex="0"
      >
        <RecordTable
          :records="rows"
          :columns="[
            { key: 'occurred_at', label: '事件发生时间（occurred_at）' },
            { key: 'source', label: '来源' },
            { key: 'event_type', label: '事件类型' },
            { key: 'status', label: '状态', kind: 'status' },
            { key: 'operation_id', label: '操作 ID' },
            { key: 'event_id', label: '事件 ID' },
          ]"
        />
      </div>
      <IrisButton
        v-if="nextCursor && !error"
        type="button"
        variant="outline"
        :disabled="loading"
        @click="loadMore"
        >加载更多</IrisButton
      >
      <p v-else-if="!nextCursor && !error">
        本页没有后续游标；仅停止本地翻页，不代表来源完整覆盖。
      </p>
    </IrisCard>
  </section>
</template>

<style scoped>
section {
  min-width: 0;
}
p {
  line-height: 1.7;
  overflow-wrap: anywhere;
}
.activity-table {
  overflow-x: auto;
  max-width: 100%;
}
.activity-table :deep(.table-scroll) {
  overflow-x: visible;
}
.activity-table :deep(table) {
  min-width: 800px;
}
.activity-table :deep(td) {
  overflow-wrap: anywhere;
  max-width: 360px;
}
</style>
