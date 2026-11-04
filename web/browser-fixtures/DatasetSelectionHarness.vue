<script setup lang="ts">
// Test-only entry: real JobsPage/Iris, synthetic API, never a login or grant.
import {
  IrisAlert,
  IrisProvider,
  SkinProvider,
  createSkinEngine,
} from "@iris-ui-kit/vue";
import { localeZhPlugin } from "@iris-ui-kit/plugin-locale-zh/core";
import type { AeroIdClient } from "../src/api/aeroId";
import JobsPage from "../src/pages/JobsPage.vue";
defineProps<{ client: AeroIdClient }>();
const skin = createSkinEngine({ skins: [], default: "light" });
</script>
<template>
  <IrisProvider :plugins="[localeZhPlugin]" locale="zh-CN">
    <SkinProvider :engine="skin">
      <main class="dataset-selection-fixture">
        <IrisAlert tone="info" title="受控任务范围选择 Fixture · 非真实登录"
          >原 JobsPage、真实 Iris 与合成数据集目录；只验证显式分组选择，不执行同步、导出或来源动作。</IrisAlert
        >
        <JobsPage :client="client" />
      </main>
    </SkinProvider>
  </IrisProvider>
</template>
<style>
.dataset-selection-fixture {
  padding: 20px;
  max-width: 1440px;
  margin-inline: auto;
}
</style>
