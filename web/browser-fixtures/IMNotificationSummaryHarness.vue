<script setup lang="ts">
// Test-only original pages and published Iris, never the production entry.
import {
  IrisAlert,
  IrisProvider,
  SkinProvider,
  createSkinEngine,
} from "@iris-ui-kit/vue";
import { localeZhPlugin } from "@iris-ui-kit/plugin-locale-zh/core";
import type { AeroIdClient } from "../src/api/aeroId";
import OverviewPage from "../src/pages/OverviewPage.vue";
import ResourcesPage from "../src/pages/ResourcesPage.vue";
import DataPage from "../src/pages/DataPage.vue";
import { useHashRoute } from "../src/router";

defineProps<{ client: AeroIdClient }>();
const skin = createSkinEngine({ skins: [], default: "light" });
const { route } = useHashRoute("resources");
</script>

<template>
  <IrisProvider :plugins="[localeZhPlugin]" locale="zh-CN">
    <SkinProvider :engine="skin">
      <main class="im-notification-fixture">
        <IrisAlert tone="info" title="IM 通知摘要 · 隔离 Fixture">
          原页面、真实 Iris 与 client，仅受控本地投影 GET；不是 Snaplink
          登录、来源启用、来源授权或部署验收。合成数据遵循已独立核实的来源序列化。
        </IrisAlert>
        <ResourcesPage v-if="route === 'resources'" :client="client" />
        <OverviewPage v-else-if="route === 'overview'" :client="client" />
        <DataPage v-else-if="route === 'data'" :client="client" />
        <p v-else>此 fixture 不提供命令、通知管理或来源 URL。</p>
      </main>
    </SkinProvider>
  </IrisProvider>
</template>

<style>
.im-notification-fixture {
  padding: 20px;
  max-width: 1440px;
  margin-inline: auto;
}
.im-notification-fixture > [data-iris-alert] {
  margin-block-end: 20px;
}
</style>
