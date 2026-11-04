import { createApp } from "vue";
import { AeroIdClient } from "../src/api/aeroId";
import { capabilityContextKey } from "../src/hooks/capabilityContext";
import { accountScopeKey } from "../src/hooks/accountContext";
import DatasetSelectionHarness from "./DatasetSelectionHarness.vue";
import {
  datasetSelectionAccountID,
  datasetSelectionClientID,
  datasetSelectionIssuer,
  datasetSelectionTenantID,
} from "./dataset-selection-data.mjs";
import "../src/style.css";
// In-memory non-JWT marker for the intercepted fixture transport, never saved.
const marker = crypto.randomUUID();
const base = new URL("/v1", location.origin).href;
const client = new AeroIdClient(base, () => marker);
const scope = JSON.stringify([
  base,
  datasetSelectionIssuer,
  datasetSelectionClientID,
  datasetSelectionTenantID,
  datasetSelectionAccountID,
]);
// One exact synthetic unresolved pointer makes the original page disabled. It is
// never queried, replayed, renewed or treated as a grant by this fixture.
const storageKey = `aero-id:command-previews:v2:${encodeURIComponent(scope)}`;
sessionStorage.removeItem(storageKey);
if (new URLSearchParams(location.search).get("case") === "dataset-selection-pending")
  sessionStorage.setItem(
    storageKey,
    JSON.stringify([
      {
        channel: "account-jobs",
        accountID: datasetSelectionAccountID,
        kind: "export",
        signature: `v1:${"a".repeat(64)}`,
        idempotencyKey: "01800000-0000-7000-8000-000000000072",
        intentID: "01800000-0000-7000-8000-000000000071",
        metadataSignature: `v1:${"b".repeat(64)}`,
      },
    ]),
  );
const report = await client.getCapabilities();
const app = createApp(DatasetSelectionHarness, { client });
app.provide(capabilityContextKey, () => report);
app.provide(accountScopeKey, () => scope);
app.mount("#root");
