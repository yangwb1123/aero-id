import { createApp } from "vue";
import { AeroIdClient } from "../src/api/aeroId";
import { capabilityContextKey } from "../src/hooks/capabilityContext";
import { accountScopeKey } from "../src/hooks/accountContext";
import VaultTenantSummaryHarness from "./VaultTenantSummaryHarness.vue";
import "../src/style.css";

// Ephemeral non-JWT marker; intercepted fixture transport only, never persisted.
const marker = crypto.randomUUID();
const base = new URL("/v1", location.origin).href;
const client = new AeroIdClient(base, () => marker);
const report = await client.getCapabilities();
// Independent synthetic scope, not inferred from source tenant id or capability reply.
const scope = JSON.stringify([
  base,
  "https://fixture.invalid",
  "browser-fixture",
  "tenant-demo",
  "01800000-0000-7000-8000-000000000002",
]);
const app = createApp(VaultTenantSummaryHarness, { client });
app.provide(capabilityContextKey, () => report);
app.provide(accountScopeKey, () => scope);
app.mount("#root");
