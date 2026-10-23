<script setup lang="ts">
// Isolated test-only entry. No OAuth/login or production authorization bypass.
import { computed } from "vue";
import {
  IrisAlert,
  IrisProvider,
  SkinProvider,
  createSkinEngine,
} from "@iris-ui-kit/vue";
import { localeZhPlugin } from "@iris-ui-kit/plugin-locale-zh/core";
import type { AeroIdClient } from "../src/api/aeroId";
import ConnectionsPage from "../src/pages/ConnectionsPage.vue";
import JobsPage from "../src/pages/JobsPage.vue";
import { routeDetails, useHashRoute } from "../src/router";

defineProps<{ client: AeroIdClient }>();
const skin = createSkinEngine({ skins: [], default: "light" });
const { route } = useHashRoute("connections");
const target = computed(() => routeDetails(route.value));
</script>

<template>
  <IrisProvider :plugins="[localeZhPlugin]" locale="zh-CN">
    <SkinProvider :engine="skin">
      <main class="scoped-account-task-fixture">
        <IrisAlert tone="info" title="受控浏览器 Fixture · 非真实登录"
          >真实 Iris 与原来源页/任务页组件；只有隔离合成 API。读取来源摘要本身
          不发命令，下方独立命令区的准备/执行只在本 fixture 中验证原
          CommandIntent 通道，不代表真实来源效果或生产授权。</IrisAlert
        >
        <ConnectionsPage
          v-if="target.page === 'connections'"
          :client="client"
        />
        <JobsPage
          v-else-if="target.page === 'jobs'"
          :client="client"
          :job-id="target.jobID"
        />
        <p v-else>
          本 fixture 只运行来源摘要到原 Job 回执的显式命令路径；其他入口请使用
          已部署环境。
        </p>
      </main>
    </SkinProvider>
  </IrisProvider>
</template>

<style>
.scoped-account-task-fixture {
  padding: 20px;
  max-width: 1440px;
  margin-inline: auto;
}
.scoped-account-task-fixture > [data-iris-alert] {
  margin-block-end: 20px;
}
</style>
