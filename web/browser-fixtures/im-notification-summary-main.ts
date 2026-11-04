import { createApp } from "vue";
import { AeroIdClient } from "../src/api/aeroId";
import { capabilityContextKey } from "../src/hooks/capabilityContext";
import { accountScopeKey } from "../src/hooks/accountContext";
import IMNotificationSummaryHarness from "./IMNotificationSummaryHarness.vue";
import "../src/style.css";

// Ephemeral, non-JWT fixture marker; no token storage or source forwarding.
const marker = crypto.randomUUID();
const base = new URL("/v1", location.origin).href;
const client = new AeroIdClient(base, () => marker);
const report = await client.getCapabilities();
const scope = JSON.stringify([
  base,
  "https://fixture.invalid",
  "browser-fixture",
  "tenant-demo",
  "01800000-0000-7000-8000-000000000002",
]);
const app = createApp(IMNotificationSummaryHarness, { client });
app.provide(capabilityContextKey, () => report);
app.provide(accountScopeKey, () => scope);
app.mount("#root");
