import type { CapabilityReport, JsonRecord } from "../types";
import { capabilityAvailable } from "../api/capabilities";
import { isTaskStatus } from "../api/taskStatus";
import {
  browserCommandContext,
  sameCapabilityContext,
} from "./commandEligibility";

// Canonical server UUIDs only; never normalize confirmation or response IDs.
export const auditContinuationUUID = (value: unknown): value is string =>
  typeof value === "string" &&
  /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/.test(value) &&
  value !== "00000000-0000-0000-0000-000000000000";
export const auditContinuationKey = (parentID: string): string =>
  `audit-export-continuation:${parentID}`;
export const continuationRecord = (value: unknown): value is JsonRecord =>
  Boolean(value) && typeof value === "object" && !Array.isArray(value);

export function auditContinuationContext(scope: string | undefined): boolean {
  if (!scope || scope.length > 8192) return false;
  const context = browserCommandContext(scope);
  if (!context || !auditContinuationUUID(context.accountID)) return false;
  const parts: unknown[] = JSON.parse(scope);
  return parts.every((part) => typeof part === "string" && part.length <= 2048);
}

export function auditParentScope(
  parent: JsonRecord | undefined,
  parentID: string,
  scope: string | undefined,
): parent is JsonRecord {
  const context = browserCommandContext(scope);
  return Boolean(
    auditContinuationContext(scope) &&
    context &&
    parent &&
    auditContinuationUUID(parentID) &&
    parent.job_id === parentID &&
    parent.job_type === "audit_export" &&
    parent.account_id === context.accountID &&
    parent.tenant_id === context.tenantID &&
    typeof parent.actor_uid === "string" &&
    parent.actor_uid.length > 0 &&
    parent.actor_uid.length <= 512 &&
    isTaskStatus(parent.status, "job_id"),
  );
}

export function auditContinuationParent(
  parent: JsonRecord | undefined,
  parentID: string,
): boolean {
  if (
    !parent ||
    !auditContinuationUUID(parentID) ||
    parent.job_id !== parentID ||
    parent.job_type !== "audit_export" ||
    (parent.status !== "completed" &&
      parent.status !== "partially_completed") ||
    !continuationRecord(parent.result)
  )
    return false;
  const result = parent.result;
  return (
    result.truncated === true &&
    result.continuation_job_id === parentID &&
    ["job_id", "account_id", "tenant_id"].every(
      (field) => result[field] === undefined || result[field] === parent[field],
    ) &&
    (result.type === undefined || result.type === "audit_export")
  );
}

// UI guidance, not authorization. The original service rechecks current caller,
// original initiator, tenant/self account, home/fence and audit permissions.
export function auditContinuationAvailable(
  parent: JsonRecord | undefined,
  parentID: string,
  report: CapabilityReport | undefined,
  scope: string | undefined,
): boolean {
  return Boolean(
    auditParentScope(parent, parentID, scope) &&
    auditContinuationParent(parent, parentID) &&
    sameCapabilityContext(report, scope) &&
    report?.home_region &&
    report.home_region === report.local_region &&
    capabilityAvailable(report, ["audit.export"]) &&
    capabilityAvailable(report, ["audit.read"]),
  );
}

export function auditContinuationGuidance(
  parent: JsonRecord | undefined,
  parentID: string,
  report: CapabilityReport | undefined,
  scope: string | undefined,
  readable: boolean,
): string {
  if (!readable)
    return "原父本次读取尚未成功、正在读取或已失败；暂停新创建，仅 GET 核实原状态。";
  if (!auditParentScope(parent, parentID, scope))
    return "原父类型、账户/租户或身份范围未确认；不能借旧详情、ownership 或其他账户续窗。";
  if (!auditContinuationParent(parent, parentID))
    return "原父未明确报告 completed/partially_completed、truncated:true 与同父续窗引用；不提供新创建资格。到期/消费不决定是否有后续。";
  if (!report || !sameCapabilityContext(report, scope))
    return "当前能力或 verified 身份范围未知；不沿用旧允许提示，暂停新创建。";
  const features = report.capabilities.filter((feature) =>
    ["audit.export", "audit.read"].includes(feature.name),
  );
  if (features.some((feature) => feature.authorization === "denied"))
    return "当前 audit.export 或 audit.read 提示明确拒绝；暂停新创建，已有原指针仍可只读核实。";
  if (
    !capabilityAvailable(report, ["audit.export"]) ||
    !capabilityAvailable(report, ["audit.read"])
  )
    return "当前 audit.export 或 audit.read 提示未知、不可用或已撤回；不能推断允许，已有原指针仍可只读核实。";
  if (!report.home_region || report.home_region !== report.local_region)
    return "原账户主区域条件未确认或不在当前区域；暂停新创建，不改父任务或扩大范围。";
  return "需要显式原父精确确认；本地提示和元数据不是 grant，后端仍最终复核当前授权。";
}

export function auditContinuationReceipt(
  value: JsonRecord,
  parentID: string,
): string | undefined {
  return auditContinuationUUID(value.job_id) &&
    value.job_id !== parentID &&
    isTaskStatus(value.status, "job_id")
    ? value.job_id
    : undefined;
}

export async function auditContinuationHash(value: string): Promise<string> {
  const digest = await crypto.subtle.digest(
    "SHA-256",
    new TextEncoder().encode(value),
  );
  return Array.from(new Uint8Array(digest), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
}

export function auditParentBinding(
  parent: JsonRecord,
  parentID: string,
): Promise<string> {
  return auditContinuationHash(
    JSON.stringify([
      parentID,
      "audit_export",
      parent.account_id,
      parent.tenant_id,
      parent.actor_uid,
    ]),
  );
}

export function auditContinuationChild(
  value: JsonRecord,
  parentID: string,
  scope: string,
  childID?: string,
): boolean {
  const context = browserCommandContext(scope);
  return Boolean(
    context &&
    auditContinuationUUID(value.job_id) &&
    value.job_id !== parentID &&
    (childID === undefined || value.job_id === childID) &&
    value.job_type === "audit_export" &&
    isTaskStatus(value.status, "job_id") &&
    value.account_id === context.accountID &&
    value.tenant_id === context.tenantID &&
    typeof value.actor_uid === "string" &&
    value.actor_uid.length > 0 &&
    value.actor_uid.length <= 512 &&
    value.idempotency_key === auditContinuationKey(parentID) &&
    continuationRecord(value.request) &&
    value.request.audit_export_continuation_job_id === parentID,
  );
}
