import type { JsonRecord } from "../types";
import { jobTimeValue } from "./jobSummaryFields";
import { operationAuditItem } from "./operationAuditSummary";

export interface AuditDisplayField {
  key: string;
  label: string;
  value: string;
}

export interface AuditBusinessSummary {
  mapped: boolean;
  action: string;
  description: string;
  note: string;
}

export interface AuditEventView {
  facts: AuditDisplayField[];
  identifiers: AuditDisplayField[];
  tamper: AuditDisplayField[];
  business: AuditBusinessSummary;
  payloadNotice: string;
  source: string;
  partition: string;
}

interface FieldSpec {
  key: string;
  label: string;
  format: (value: unknown) => string;
}

const missing = "未提供";
const invalid = "字段无效（未展示）";

// Mirrors the published action shapes emitted by internal/service/operation_audit.go
// and mapped by operationAuditSummary.ts. This is display-only, never a server
// redaction allow-list or a claim that the source effect happened.
const operationActions = new Set([
  "operation.requested",
  "operation.started",
  "operation.step.finished",
  "operation.step.expired",
  "operation.compensating",
  "operation.compensation.finished",
  "operation.compensation.reconciled",
  "operation.compensation.expired",
  "operation.compensation.deferred",
  "operation.execution.blocked",
  "operation.reconciled",
  "operation.finished",
]);

function text(value: unknown): string {
  if (value === undefined || value === null || value === "") return missing;
  return typeof value === "string" && value.length <= 512 ? value : invalid;
}

function integer(value: unknown): string {
  if (value === undefined || value === null || value === "") return missing;
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0
    ? String(value)
    : invalid;
}

function time(value: unknown): string {
  if (value === undefined || value === null || value === "") return missing;
  const parsed = jobTimeValue(value);
  if (parsed === undefined) return invalid;
  return new Date(parsed)
    .toISOString()
    .replace("T", " ")
    .replace(/\.\d{3}Z$/, " UTC");
}

const factFields: FieldSpec[] = [
  { key: "actor_uid", label: "操作者 (Actor UID)", format: text },
  { key: "resource_type", label: "资源类型", format: text },
  { key: "resource_id", label: "资源 ID", format: text },
  { key: "action", label: "原 Action", format: text },
  { key: "account_id", label: "账户 ID (Account ID)", format: text },
  { key: "tenant_id", label: "租户 ID (Tenant ID)", format: text },
  { key: "occurred_at", label: "事实时间 (occurred_at)", format: time },
  { key: "created_at", label: "记录时间 (created_at)", format: time },
  { key: "source", label: "来源", format: text },
  { key: "source_region", label: "来源区域", format: text },
  { key: "partition_key", label: "分区", format: text },
  { key: "chain_sequence", label: "链序号", format: integer },
];

const identifierFields: FieldSpec[] = [
  { key: "id", label: "ID", format: text },
  { key: "event_id", label: "Event ID", format: text },
  { key: "operation_id", label: "Operation ID", format: text },
  { key: "correlation_id", label: "Correlation ID", format: text },
  { key: "causation_id", label: "Causation ID", format: text },
  { key: "request_id", label: "Request ID", format: text },
  { key: "trace_id", label: "Trace ID", format: text },
  { key: "account_id", label: "Account ID", format: text },
  { key: "tenant_id", label: "Tenant ID", format: text },
];

const tamperFields: FieldSpec[] = [
  { key: "hash_version", label: "Hash 版本", format: integer },
  { key: "payload_hash", label: "Payload Hash", format: text },
  { key: "previous_hash", label: "Previous Hash", format: text },
  { key: "record_hash", label: "Record Hash", format: text },
  { key: "signature_version", label: "签名版本", format: integer },
  { key: "signature", label: "签名", format: text },
];

function project(
  event: JsonRecord,
  fields: readonly FieldSpec[],
): AuditDisplayField[] {
  return fields.map(({ key, label, format }) => ({
    key,
    label,
    value: format(event[key]),
  }));
}

function businessSummary(event: JsonRecord): AuditBusinessSummary {
  const rawAction = event.action;
  const action = typeof rawAction === "string" ? rawAction : "";
  const mapped = event.source === "aero-id" && operationActions.has(action);
  if (!mapped) {
    return {
      mapped: false,
      action: text(rawAction),
      description: "",
      note: "此 action 未映射业务说明；仅显示原 action 码，不展开原始 Payload 或未知嵌套字段。",
    };
  }
  return {
    mapped: true,
    action,
    description: operationAuditItem(event, 0).description ?? "",
    note: "业务说明仅使用已发布 Operation 事实的白名单字段，不等于来源效果、当前授权、回滚或完整历史证明。",
  };
}

function payloadNotice(mapped: boolean): string {
  return mapped
    ? "原始 Payload 不在此展开；业务说明只读取已发布 Operation 事实的白名单字段。"
    : "原始 Payload 与未知嵌套字段不展开；本详情不读取来源正文、对象字节或未知字段。";
}

/** Project an audit event into bounded, display-only fields. */
export function auditEventView(event: JsonRecord): AuditEventView {
  const business = businessSummary(event);
  return {
    facts: project(event, factFields),
    identifiers: project(event, identifierFields),
    tamper: project(event, tamperFields),
    business,
    payloadNotice: payloadNotice(business.mapped),
    source: text(event.source),
    partition: text(event.partition_key),
  };
}
