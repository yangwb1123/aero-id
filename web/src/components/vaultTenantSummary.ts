import type { JsonRecord } from "../types";
import type { ResourceSummary } from "./resourceSummary";
import {
  invalid,
  maxVisibleReferences,
  missing,
  summaryRecord,
  summaryText,
} from "./resourceSummaryFields";

export interface VaultTenantRow {
  id: string;
  status: string;
}
// Pinned public seam: aero-vault aa60f7601ab48293dfec7b9d826b28dcb1da3ef2,
// accountSummaryDatasets/accountSummaryTenant. This is not deployment acceptance.
function tenantStatus(value: unknown): string {
  if (value === undefined || value === null) return missing;
  if (!summaryText(value)) return invalid;
  if (value === "active") return "active（Vault 报告为活跃）";
  if (value === "unknown") return "unknown（Vault 未查到租户行）";
  return "不支持的租户状态（未展示原值）";
}
function tenantRow(value: unknown): VaultTenantRow | undefined {
  if (!summaryRecord(value)) return undefined;
  const id = summaryText(value.id);
  if (!id || !id.trim()) return undefined;
  return { id, status: tenantStatus(value.status) };
}
function invalidList(summary: ResourceSummary): void {
  summary.state = "租户列表无效";
  summary.tone = "danger";
  summary.listMessage = "租户列表字段无效，未展示";
  summary.warnings.push(
    "列表类型、可见行或租户 ID 无效/重复；不借 tenant_id、name 或嵌套 data 补位，不能当作空结果。",
  );
}
export function applyVaultTenants(
  summary: ResourceSummary,
  data: JsonRecord,
): void {
  if (data.items === undefined || data.items === null) {
    summary.listMessage = `租户列表：${missing}`;
    summary.tone = "warning";
    summary.warnings.push("来源未提供租户列表；不能当作完整空结果。");
    return;
  }
  if (!Array.isArray(data.items)) {
    invalidList(summary);
    return;
  }
  // Only this prefix is validated; neither length nor a source total is a census.
  const rows = data.items.slice(0, maxVisibleReferences).map(tenantRow);
  if (
    rows.some((row) => !row) ||
    new Set(rows.map((row) => row?.id)).size !== rows.length
  ) {
    invalidList(summary);
    return;
  }
  summary.tenants = rows as VaultTenantRow[];
  summary.listMessage = rows.length
    ? `本页显示 ${rows.length} 条租户记录（不是来源总数）`
    : data.truncated === true
      ? "投影已截断，不能确定租户列表是否为空"
      : "本次投影未列出租户；不证明远端没有租户。";
  if (data.items.length > maxVisibleReferences)
    summary.warnings.push(
      `页面仅显示前 ${maxVisibleReferences} 条租户记录，其余未验证或展示；不能据此计算来源总数。`,
    );
  if (
    summary.tenants.some(
      (row) =>
        ![
          "active（Vault 报告为活跃）",
          "unknown（Vault 未查到租户行）",
        ].includes(row.status),
    )
  ) {
    summary.tone = "warning";
    summary.warnings.push(
      "部分租户状态缺失、字段无效或不支持；仅展示固定提示，不为状态补默认值或推导生命周期。",
    );
  }
}
