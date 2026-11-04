<script setup lang="ts">
// Test-only original page composition; never imported by the production entry.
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
      <main class="vault-tenant-fixture">
        <IrisAlert tone="info" title="Vault 租户摘要 · 隔离 Fixture">
          真实 Iris / 原页面与 client，只有受控合成 GET；不是 Snaplink
          登录、来源启用、来源授权或部署验收。
        </IrisAlert>
        <ResourcesPage v-if="route === 'resources'" :client="client" />
        <OverviewPage v-else-if="route === 'overview'" :client="client" />
        <DataPage v-else-if="route === 'data'" :client="client" />
        <p v-else>此 fixture 不提供任务、来源管理或来源 URL。</p>
      </main>
    </SkinProvider>
  </IrisProvider>
</template>

<style>
.vault-tenant-fixture {
  padding: 20px;
  max-width: 1440px;
  margin-inline: auto;
}
.vault-tenant-fixture > [data-iris-alert] {
  margin-block-end: 20px;
}
</style>
