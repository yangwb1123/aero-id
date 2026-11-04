import { createApp } from "vue";
import { AeroIdClient } from "../src/api/aeroId";
import { accountScopeKey } from "../src/hooks/accountContext";
import { capabilityContextKey } from "../src/hooks/capabilityContext";
import ActivityHarness from "./ActivityHarness.vue";
import "../src/style.css";

// Ephemeral non-JWT fixture marker, intercepted only on the owned test origin.
const marker = crypto.randomUUID();
const base = new URL("/v1", location.origin).href;
const client = new AeroIdClient(base, () => marker);
async function mountActivityFixture(): Promise<void> {
  const report = await client.getCapabilities();
  const scope = JSON.stringify([
    base,
    report.issuer,
    report.client_id,
    report.tenant_id,
    report.account_id,
  ]);
  const app = createApp(ActivityHarness, { client });
  app.provide(capabilityContextKey, () => report);
  app.provide(accountScopeKey, () => scope);
  app.mount("#root");
}
void mountActivityFixture();
