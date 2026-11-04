import type { JsonRecord } from "../types";
import type { ResourceSummary } from "./resourceSummary";
import {
  invalid,
  maxVisibleReferences,
  missing,
  summaryRecord,
  type SummaryField,
} from "./resourceSummaryFields";
import { notificationTime } from "./imNotificationSummaryTime";

export interface IMNotificationRow {
  id: string;
  fields: SummaryField[];
  valid: boolean;
}
const kinds: Record<string, string> = {
  mention: "提及",
  reply: "回复",
  reaction: "表情回应",
  saved_search: "保存的搜索",
  aggregate_reply: "聚合回复",
};
// Source ULIDs remain opaque references; no account UUID conversion or URLs.
function sourceID(value: unknown): string | undefined {
  return typeof value === "string" &&
    /^[0-7][0-9A-HJKMNP-TV-Z]{25}$/.test(value)
    ? value
    : undefined;
}
function kindField(value: unknown): string {
  if (value === undefined) return missing;
  if (typeof value !== "string") return invalid;
  return Object.hasOwn(kinds, value)
    ? kinds[value]!
    : "不支持的通知类型（未展示原值）";
}
function aggregateField(value: unknown): string {
  if (value === null) return "来源未提供聚合数（null）";
  if (value === undefined) return missing;
  return typeof value === "number" &&
    Number.isInteger(value) &&
    value >= 0 &&
    value <= 4294967295
    ? `${value.toLocaleString("en-US")} 条（来源聚合数）`
    : invalid;
}
function importanceField(value: unknown): string {
  if (value === undefined) return missing;
  return typeof value === "number" &&
    Number.isFinite(value) &&
    value >= 0 &&
    value <= 1
    ? String(value)
    : invalid;
}
function actorField(value: unknown): string {
  if (value === null) return "来源未提供发起者（null）";
  return value === undefined ? missing : (sourceID(value) ?? invalid);
}
function readFields(value: unknown): {
  fields: SummaryField[];
  valid: boolean;
} {
  if (value === null)
    return {
      valid: true,
      fields: [
        { label: "来源报告的读取状态", value: "未读（来源报告）" },
        { label: "来源报告的读取时间", value: "未报告读取时间（来源 null）" },
      ],
    };
  const time = notificationTime(value);
  return {
    valid: time.state === "valid",
    fields: [
      {
        label: "来源报告的读取状态",
        value: time.state === "valid" ? "已读（来源报告）" : "读取状态未知",
      },
      { label: "来源报告的读取时间", value: time.text },
    ],
  };
}
function notificationRow(value: unknown): IMNotificationRow | undefined {
  if (!summaryRecord(value)) return undefined;
  const id = sourceID(value.notification_id);
  const room = sourceID(value.room_id);
  const message = sourceID(value.message_id);
  if (!id || !room || !message) return undefined;
  const created = notificationTime(value.created_at);
  const read = readFields(value.read_at);
  const fields: SummaryField[] = [
    { label: "通知引用 ID", value: id },
    { label: "房间引用 ID", value: room },
    { label: "消息引用 ID", value: message },
    { label: "通知类型", value: kindField(value.kind) },
    { label: "来源发起者引用 ID", value: actorField(value.actor_id) },
    { label: "来源报告的创建时间", value: created.text },
    ...read.fields,
    { label: "来源报告的聚合数", value: aggregateField(value.aggregate_count) },
    {
      label: "来源重要度（启发式，0–1）",
      value: importanceField(value.importance_score),
    },
  ];
  const badField = fields.some(
    (field) => field.value === invalid || field.value === missing,
  );
  const knownKind =
    typeof value.kind === "string" && Object.hasOwn(kinds, value.kind);
  return {
    id,
    fields,
    valid: !badField && knownKind && created.state === "valid" && read.valid,
  };
}
function issue(summary: ResourceSummary, warning: string): void {
  summary.tone = "warning";
  if (summary.state === "本地投影可读") summary.state = "通知字段待核实";
  summary.warnings.push(warning);
}
function invalidSummary(summary: ResourceSummary, detail: string): void {
  summary.state = "通知摘要字段无效";
  summary.tone = "danger";
  summary.detail = detail;
}
function applyList(summary: ResourceSummary, data: JsonRecord): void {
  if (data.items === undefined || data.items === null) {
    summary.listMessage = "通知列表：来源未提供";
    issue(summary, "缺失通知列表不能当作完整空收件摘要。");
    return;
  }
  const rows = Array.isArray(data.items)
    ? Array.from(data.items.slice(0, maxVisibleReferences), notificationRow)
    : undefined;
  if (
    !rows ||
    rows.some((row) => !row) ||
    new Set(rows.map((row) => row?.id)).size !== rows.length
  ) {
    summary.state = "通知列表无效";
    summary.tone = "danger";
    summary.listMessage = "通知列表字段无效，未展示";
    summary.warnings.push(
      "列表、可见行或来源引用 ID 无效/重复；不借别名或嵌套 data 补位，不能当作成功空结果。",
    );
    return;
  }
  summary.notifications = rows as IMNotificationRow[];
  summary.listMessage = rows.length
    ? `本页显示 ${rows.length} 条通知引用（不是来源总数）`
    : data.truncated === true
      ? "投影已截断，不能确定通知是否为空"
      : "本次投影未列出通知引用；不证明远端没有通知。";
  if ((data.items as unknown[]).length > maxVisibleReferences)
    summary.warnings.push(
      `页面仅显示前 ${maxVisibleReferences} 条通知引用，其余未验证或展示；不能据此计算来源总数。`,
    );
  if (summary.notifications.some((row) => !row.valid))
    issue(
      summary,
      "部分通知字段缺失、无效或不支持；仅展示固定提示，不补零或推断已读/未读，行时间不由聚合时间补齐。",
    );
}
function applyAccountStatus(
  summary: ResourceSummary,
  data: JsonRecord,
): boolean {
  const status = data.source_account_status;
  if (status !== "active" && status !== "not_found") {
    summary.state =
      status === undefined
        ? "通知来源状态缺失"
        : typeof status === "string"
          ? "不支持的来源账户状态"
          : "通知摘要字段无效";
    summary.tone = "warning";
    summary.detail =
      "来源账户状态缺失、无效或不支持（未展示原值）；不能推断正常账户或空通知。";
    return false;
  }
  if (typeof data.truncated !== "boolean") {
    invalidSummary(
      summary,
      "来源截断标记缺失或无效；不能将缺失当作完整通知摘要。",
    );
    return false;
  }
  if (status === "active") return true;
  if (
    !Array.isArray(data.items) ||
    data.items.length !== 0 ||
    data.unread_count !== 0 ||
    data.truncated !== false
  ) {
    invalidSummary(
      summary,
      "来源 not_found 摘要形状不一致，未展示业务值；不能当作正常未读零或空通知。",
    );
    return false;
  }
  if (summary.state === "陈旧投影")
    summary.warnings.push(
      "未关联状态来自历史通知摘要，不代表来源当前账户状态或当前未读数。",
    );
  summary.state = "未关联 IM 账户";
  summary.tone = "neutral";
  summary.detail =
    "来源报告尚未关联 IM 账户，不等于空通知或正常未读零，也不是 Snaplink 身份未关联/停用；只读摘要不会创建来源账户。";
  return false;
}
// Pinned public notification_dataset at aero-im f6857f2c96931b13293aa206456b039db47ab0d3.
// Pure builder serialization was characterized independently; this is not source enablement.
export function applyIMNotifications(
  summary: ResourceSummary,
  data: JsonRecord,
): void {
  if (summary.state === "陈旧投影")
    summary.detail =
      "下面是已保存的历史通知摘要，不代表当前未读数、来源状态或操作资格。";
  if (!applyAccountStatus(summary, data)) return;
  if (
    summary.metadata.some(
      (field) => field.value === missing || field.value === invalid,
    )
  )
    issue(
      summary,
      "来源元数据缺失或无效；无法据此确认新鲜度，行时间不由聚合时间补齐。",
    );
  const unread = data.unread_count;
  const validCount =
    typeof unread === "number" && Number.isSafeInteger(unread) && unread >= 0;
  summary.fields = [
    { label: "来源报告的 IM 账户状态", value: "active（仅 IM 报告）" },
    {
      label: "来源报告的未读数",
      value:
        unread === undefined
          ? missing
          : validCount
            ? `${unread.toLocaleString("en-US")} 条`
            : invalid,
    },
  ];
  summary.warnings.push(
    "未读数来自来源独立查询，不与可见列表或未读行数作等式验证；不是来源总数、跨源同时点或因果水位。",
  );
  if (!validCount)
    issue(summary, "未读数缺失、无效或超出安全整数范围，未补零或强转。");
  if (data.truncated) {
    if (summary.state === "本地投影可读") summary.state = "部分投影（已截断）";
    summary.tone = "warning";
    summary.warnings.push(
      "来源投影已截断：来源仅保留前 50 条通知；未提供的引用不是已验证的空结果。",
    );
  }
  applyList(summary, data);
}
