<script setup lang="ts">
import { computed } from "vue";
import { IrisCard } from "@iris-ui-kit/vue";
import type { CapabilityReport, DatasetCapability } from "../types";
import { jobDatasetLabels, jobSourceLabels } from "./jobSummaryFields";

const props = defineProps<{ report?: CapabilityReport }>();

function countConfirmed(states: (boolean | undefined)[]): string {
  const known = states.filter((value) => value !== undefined).length;
  const positive = states.filter((value) => value === true).length;
  const count = known > 0 ? `${positive} / ${known} 项已确认` : "未确认";
  const unknown = states.length - known;
  return unknown > 0 ? `${count} · ${unknown} 项状态未知` : count;
}

function localFreshness(item: DatasetCapability): boolean | undefined {
  if (item.reason_code === "capability.projection_unknown") return undefined;
  if (item.status === "fresh" && item.fresh === true) return true;
  if (
    (item.status === "stale" || item.status === "unavailable") &&
    item.fresh === false
  )
    return false;
  return undefined;
}

const sources = computed(() =>
  Object.entries(jobSourceLabels).map(([source, label]) => {
    const expected = Object.keys(jobDatasetLabels).filter((name) =>
      name.startsWith(`${source}.`),
    );
    const items = (props.report?.datasets ?? []).filter(
      (item) => item.source === source && expected.includes(item.name),
    );
    return {
      source,
      label,
      reported: items.length,
      expected: expected.length,
      totalMissing: expected.length - items.length,
      metrics: [
        ["已注册", countConfirmed(items.map((item) => item.registered))],
        ["摘要已配置", countConfirmed(items.map((item) => item.enabled))],
        [
          "本地读取资格允许",
          countConfirmed(
            items.map((item) => {
              if (item.authorization === "allowed") return true;
              if (item.authorization === "denied") return false;
              return undefined;
            }),
          ),
        ],
        ["本地投影新鲜", countConfirmed(items.map(localFreshness))],
      ],
    };
  }),
);
</script>

<template>
  <IrisCard variant="outline">
    <template #header
      ><h2 class="source-status-title">来源数据集状态</h2></template
    >
    <p v-if="!report" role="status">
      当前能力报告不可用。确认本人账户读取资格后可查看数据集状态。
    </p>
    <template v-else>
      <p>
        只统计本次能力报告中可识别的数据集。每项显示满足条件的数量和状态已确认的范围。配置状态不表示来源健康，读取资格只覆盖本人账户的本地投影。
      </p>
      <p v-if="report.partial" role="status">
        能力报告包含未确认项，已确认的状态仍可查看。
      </p>
      <div class="source-status-grid">
        <section
          v-for="group in sources"
          :key="group.source"
          :aria-label="group.label"
          :data-source-status="group.source"
        >
          <h3>{{ group.label }}</h3>
          <p v-if="group.reported === 0">
            本次报告未提供此来源的数据集状态。已知目录包含
            {{ group.expected }} 项。
          </p>
          <template v-else>
            <p>
              报告 {{ group.reported }} / {{ group.expected }} 项<span
                v-if="group.totalMissing"
                >，{{ group.totalMissing }} 项未报告</span
              >
            </p>
            <dl>
              <div v-for="[label, count] in group.metrics" :key="label">
                <dt>{{ label }}</dt>
                <dd>{{ count }}</dd>
              </div>
            </dl>
          </template>
        </section>
      </div>
      <p>
        报告生成于 {{ report.generated_at }} · 当前区域
        {{ report.local_region }}
      </p>
    </template>
  </IrisCard>
</template>

<style scoped>
.source-status-title {
  margin: 0;
  font: inherit;
}
.source-status-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 16rem), 1fr));
  gap: 1rem;
}
.source-status-grid section {
  padding: 0.75rem;
  border: 1px solid var(--iris-border);
  border-radius: 0.5rem;
  overflow-wrap: anywhere;
}
.source-status-grid h3 {
  margin-block: 0 0.5rem;
}
.source-status-grid dl {
  display: grid;
  gap: 0.5rem;
  margin-block-end: 0;
}
.source-status-grid dd {
  margin-inline-start: 0;
}
</style>
