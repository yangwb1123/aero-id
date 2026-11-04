import type { JsonRecord } from "../types";

export interface SummaryField {
  label: string;
  value: string;
}
export const missing = "来源未提供";
export const invalid = "字段无效（未展示）";
export const maxVisibleReferences = 50;

export function summaryRecord(value: unknown): value is JsonRecord {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}
export function summaryText(
  value: unknown,
  maxLength = 512,
): string | undefined {
  return typeof value === "string" &&
    value.length > 0 &&
    value.length <= maxLength &&
    !/[\p{Cc}\p{Cf}]/u.test(value)
    ? value
    : undefined;
}
export function textField(value: unknown): string {
  return value === undefined || value === null
    ? missing
    : (summaryText(value) ?? invalid);
}
export function countField(value: unknown, unit: string): string {
  if (value === undefined || value === null) return missing;
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0
    ? `${value.toLocaleString("en-US")} ${unit}`
    : invalid;
}
function timeField(value: unknown): string {
  if (value === undefined || value === null) return missing;
  return typeof value === "string" &&
    value.length <= 40 &&
    /^\d{4}-\d{2}-\d{2}T.*(?:Z|[+-]\d{2}:\d{2})$/.test(value) &&
    Number.isFinite(Date.parse(value)) &&
    !value.startsWith("0001-")
    ? value
    : invalid;
}
export function metadataOf(snapshot: JsonRecord): SummaryField[] {
  return [
    { label: "来源区域", value: textField(snapshot.source_region) },
    {
      label: "来源版本",
      value:
        snapshot.version === 0
          ? invalid
          : countField(snapshot.version, "（仅该来源）"),
    },
    { label: "来源生成时间", value: timeField(snapshot.generated_at) },
    { label: "最后同步时间", value: timeField(snapshot.last_synced_at) },
    { label: "投影到期时间", value: timeField(snapshot.expires_at) },
  ];
}
export function usageFields(data: JsonRecord): SummaryField[] {
  return [
    { label: "用量所属租户", value: textField(data.tenant_id) },
    { label: "已报告存储用量", value: countField(data.used_bytes, "B") },
    { label: "已报告对象用量", value: countField(data.used_objects, "个对象") },
    {
      label: "存储配额上限（来源原值）",
      value: countField(data.max_bytes, "B"),
    },
    {
      label: "对象配额上限（来源原值）",
      value: countField(data.max_objects, "个对象"),
    },
  ];
}
