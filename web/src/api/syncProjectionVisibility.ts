import { accountDatasetLabels } from "../accountDatasets";
import { rfc3339Nanoseconds } from "../rfc3339";
import type { JsonRecord } from "../types";
import { isCanonicalTaskID } from "./taskStatus";
import {
  AeroIdError,
  requireDataEnvelope,
  type AeroIdTransport,
} from "./transport";

export const projectionVisibilityCapability =
  "account.projection_visibility.read";

export interface SyncProjectionVisibilityItem {
  source: "snaplink" | "aero-im" | "aero-vault";
  dataset: string;
  execution_attempt: number;
  state: "current" | "changed" | "missing";
}

export interface SyncProjectionVisibility {
  job_id: string;
  observed_at: string;
  status: "observed" | "unverified";
  items: SyncProjectionVisibilityItem[];
}

function invalidObservation(): never {
  throw new AeroIdError(0, "response.invalid", "本地投影核对响应无效。");
}

function isProjectionSource(
  value: unknown,
): value is SyncProjectionVisibilityItem["source"] {
  return value === "snaplink" || value === "aero-im" || value === "aero-vault";
}

function readItem(value: unknown): SyncProjectionVisibilityItem {
  if (!value || typeof value !== "object" || Array.isArray(value))
    invalidObservation();
  const { source, dataset, execution_attempt, state } = value as JsonRecord;
  if (
    Object.keys(value).length !== 4 ||
    !isProjectionSource(source) ||
    typeof dataset !== "string" ||
    !Object.hasOwn(accountDatasetLabels, dataset) ||
    !dataset.startsWith(`${source}.`) ||
    typeof execution_attempt !== "number" ||
    !Number.isSafeInteger(execution_attempt) ||
    execution_attempt < 1 ||
    (state !== "current" && state !== "changed" && state !== "missing")
  )
    invalidObservation();
  return { source, dataset, execution_attempt, state };
}

export async function readSyncProjectionVisibility(
  transport: AeroIdTransport,
  id: string,
  signal?: AbortSignal,
): Promise<SyncProjectionVisibility> {
  if (!isCanonicalTaskID(id))
    throw new AeroIdError(0, "request.invalid", "任务 ID 无效。");
  const response = await transport.request(
    "GET",
    `/sync/jobs/${id}/projection-visibility`,
    { signal },
  );
  const data = requireDataEnvelope(response);
  const { job_id, observed_at, status, items } = data;
  if (
    Object.keys(data).length !== 4 ||
    job_id !== id ||
    typeof observed_at !== "string" ||
    !observed_at.endsWith("Z") ||
    rfc3339Nanoseconds(observed_at) === undefined ||
    (status !== "observed" && status !== "unverified") ||
    !Array.isArray(items) ||
    items.length > 11 ||
    (status === "observed") !== items.length > 0
  )
    invalidObservation();
  const checked = items.map(readItem);
  if (new Set(checked.map((item) => item.dataset)).size !== checked.length)
    invalidObservation();
  return { job_id, observed_at, status, items: checked };
}
