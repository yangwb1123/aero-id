<script setup lang="ts">
// Isolated synthetic transport only; no login, real grants, sources or objects.
import { computed } from "vue";
import {
  IrisAlert,
  IrisProvider,
  SkinProvider,
  createSkinEngine,
} from "@iris-ui-kit/vue";
import { localeZhPlugin } from "@iris-ui-kit/plugin-locale-zh/core";
import type { AeroIdClient } from "../src/api/aeroId";
import JobsPage from "../src/pages/JobsPage.vue";
import { routeDetails, useHashRoute } from "../src/router";
defineProps<{ client: AeroIdClient }>();
const skin = createSkinEngine({ skins: [], default: "light" });
const { route } = useHashRoute("jobs");
const target = computed(() => routeDetails(route.value));
</script>
<template>
  <IrisProvider :plugins="[localeZhPlugin]" locale="zh-CN">
    <SkinProvider :engine="skin">
      <main class="audit-export-continuation-fixture">
        <IrisAlert tone="info" title="审计续窗受控 Fixture · 非真实登录"
          >真实 Iris、原 JobsPage/JobDetails 与原 HTTP
          client；仅合成审计元数据，不连接
          OIDC、来源或制品存储。新窗口不是旧制品重生成。</IrisAlert
        >
        <JobsPage
          v-if="target.page === 'jobs'"
          :client="client"
          :job-id="target.jobID"
        />
        <p v-else>该受控入口只核原 Job 路由，不提供其他 authority。</p>
      </main>
    </SkinProvider>
  </IrisProvider>
</template>
<style>
.audit-export-continuation-fixture {
  padding: 16px;
  max-width: 1440px;
  margin-inline: auto;
  min-width: 0;
}
.audit-export-continuation-fixture > [data-iris-alert] {
  margin-block-end: 20px;
}
</style>
