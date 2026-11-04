import { createApp } from "vue";
import { AeroIdClient } from "../src/api/aeroId";
import { accountScopeKey } from "../src/hooks/accountContext";
import { capabilityContextKey } from "../src/hooks/capabilityContext";
import AuditExportContinuationHarness from "./AuditExportContinuationHarness.vue";
import "../src/style.css";
// Ephemeral non-JWT marker only in memory; never saved or logged.
const marker = crypto.randomUUID();
const base = new URL("/v1", location.origin).href;
const client = new AeroIdClient(base, () => marker);
const scenario = new URLSearchParams(location.search).get("case");
const accountID =
  scenario === "audit-continuation-wrong-scope"
    ? "01800000-0000-7000-8000-000000000099"
    : "01800000-0000-7000-8000-000000000002";
// Independent synthetic verified-context seam, not derived from a capability
// reply and not a production authentication path.
const scope = JSON.stringify([
  base,
  "https://fixture.invalid",
  "browser-fixture",
  "tenant-demo",
  accountID,
]);
const report = await client.getCapabilities();
const app = createApp(AuditExportContinuationHarness, { client });
app.provide(accountScopeKey, () => scope);
app.provide(capabilityContextKey, () => report);
app.mount("#root");
