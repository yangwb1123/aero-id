<script setup lang="ts">
import { computed } from "vue";
import { IrisAlert } from "@iris-ui-kit/vue";
import type { ActivityPageData } from "../api/activityPage";

const props = defineProps<{ page: ActivityPageData; pageNumber: number }>();
const errors = computed(() => Object.entries(props.page.source_errors ?? {}));
const stale = computed(() => props.page.stale_datasets ?? []);
const partialText = computed(() =>
  props.page.partial === true
    ? "部分结果：本次聚合标记 partial=true"
    : props.page.partial === false
      ? "本次未标记部分结果（partial=false），不代表完整覆盖"
      : "部分状态未知：响应未提供 partial",
);
</script>

<template>
  <section data-activity-summary :aria-label="`第 ${pageNumber} 页读取状态`">
    <h2>第 {{ pageNumber }} 页 · 本地查询状态</h2>
    <IrisAlert
      :tone="page.partial === false ? 'info' : 'warning'"
      :title="partialText"
    >
      只描述这一页已采用的本地读取；没有 coverage/complete
      契约，不据此确认全量或跨源同一时点。
    </IrisAlert>
    <dl>
      <div>
        <dt>本次聚合生成时间（generated_at）</dt>
        <dd>
          <time v-if="page.generated_at" :datetime="page.generated_at">{{
            page.generated_at
          }}</time>
          <span v-else>生成时间未知：响应未提供</span>
        </dd>
      </div>
      <div>
        <dt>来源故障（source_errors）</dt>
        <dd>
          <ul v-if="errors.length">
            <li v-for="[source, code] in errors" :key="source">
              {{ source }}：{{ code }}
            </li>
          </ul>
          <span v-else-if="page.source_errors === undefined"
            >来源故障状态未知：响应未提供</span
          >
          <span v-else>本次未报告来源故障，不代表来源健康</span>
        </dd>
      </div>
      <div>
        <dt>陈旧数据集（stale_datasets）</dt>
        <dd>
          <ul v-if="stale.length">
            <li v-for="(dataset, index) in stale" :key="index">
              {{ dataset }}
            </li>
          </ul>
          <span v-else-if="page.stale_datasets === undefined"
            >陈旧范围未知：响应未提供</span
          >
          <span v-else>本次未报告陈旧数据集，不代表来源新鲜</span>
        </dd>
      </div>
    </dl>
    <p>
      聚合生成时间不是事件发生时间、来源版本或新鲜度/因果水位。没有后续游标也不证明完整历史；空页不证明来源全量为空。
    </p>
  </section>
</template>

<style scoped>
section {
  min-width: 0;
  margin-block: 16px;
  overflow-wrap: anywhere;
}
h2 {
  font-size: 1rem;
}
dl > div {
  margin-block: 12px;
}
dt {
  font-weight: 600;
}
dd {
  margin-inline-start: 0;
}
p,
li,
dd {
  line-height: 1.7;
}
</style>
