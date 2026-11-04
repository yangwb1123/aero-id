<script setup lang="ts">
// Test-only entry: original page/client and published Iris, never a login grant.
import {
  IrisAlert,
  IrisProvider,
  SkinProvider,
  createSkinEngine,
} from "@iris-ui-kit/vue";
import { localeZhPlugin } from "@iris-ui-kit/plugin-locale-zh/core";
import type { AeroIdClient } from "../src/api/aeroId";
import ActivityPage from "../src/pages/ActivityPage.vue";
defineProps<{ client: AeroIdClient }>();
const skin = createSkinEngine({ skins: [], default: "light" });
</script>

<template>
  <IrisProvider :plugins="[localeZhPlugin]" locale="zh-CN">
    <SkinProvider :engine="skin">
      <main class="activity-fixture">
        <IrisAlert tone="info" title="受控近期活动 Fixture · 非真实登录"
          >原近期活动页面、真实 Iris 与隔离合成 HTTP；不验证 Snaplink
          身份、来源健康或远端事件效果。</IrisAlert
        >
        <ActivityPage :client="client" />
      </main>
    </SkinProvider>
  </IrisProvider>
</template>

<style>
.activity-fixture {
  padding: 20px;
  max-width: 1440px;
  margin-inline: auto;
  min-width: 0;
}
.activity-fixture > [data-iris-alert] {
  margin-block-end: 20px;
}
</style>
