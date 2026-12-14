import type { JsonRecord } from "../types";
import { accountDatasetLabels as jobDatasetLabels } from "../accountDatasets";

export { jobDatasetLabels };
export const jobSourceLabels: Record<string, string> = {
  snaplink: "Snaplink",
  "aero-im": "Aero IM",
  "aero-vault": "Aero Vault",
};
export function jobRecord(value: unknown): JsonRecord | undefined {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? (value as JsonRecord)
    : undefined;
}
export function jobText(value: unknown): string {
  return typeof value === "string" && value.length > 0 && value.length <= 512
    ? value
    : "来源未提供";
}
export function jobCount(value: unknown): string {
  if (value === undefined || value === null) return "来源未提供";
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0
    ? value.toLocaleString("en-US")
    : "字段无效（未展示）";
}
export function jobFlag(value: unknown, yes: string, no: string): string {
  if (value === undefined || value === null) return "来源未提供";
  if (typeof value !== "boolean") return "字段无效（未展示）";
  return value ? yes : no;
}

export function summaryReplyCompleteness(value: unknown): string {
  if (value == null) return "本次结果未报告";
  return jobFlag(value, "所请求摘要已报告完整", "所请求摘要不完整");
}

const applicationReceipts: Record<string, string> = {
  applied: "已记录摘要应用（未记录逐数据集写入）",
  stale_ignored: "旧版本摘要已忽略（未据此覆盖新投影）",
  reconciled: "已记录投影对账",
  incomplete: "已记录不完整摘要，未写入该摘要的投影",
};

export function summaryApplicationReceipt(value: unknown): string {
  if (value == null) return "本次结果未报告";
  return typeof value === "string" && Object.hasOwn(applicationReceipts, value)
    ? applicationReceipts[value]
    : "字段无效（未展示）";
}

export const projectionVisibilityUnverified =
  "本次结果在当前投影中的可见性未核验";

function validCalendar(value: string): boolean {
  const [year, month, day, hour, minute, second] = value
    .slice(0, 19)
    .split(/[-T:]/)
    .map(Number);
  const days = new Date(Date.UTC(year, month, 0)).getUTCDate();
  return (
    month >= 1 &&
    month <= 12 &&
    day >= 1 &&
    day <= days &&
    hour <= 23 &&
    minute <= 59 &&
    second <= 59
  );
}
export function jobTimeValue(value: unknown): number | undefined {
  if (
    typeof value !== "string" ||
    value.length > 64 ||
    !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/.test(
      value,
    ) ||
    !validCalendar(value)
  )
    return undefined;
  const time = Date.parse(value);
  return Number.isFinite(time) ? time : undefined;
}
export function jobTime(value: unknown): string {
  if (value === undefined || value === null) return "来源未提供";
  const time = jobTimeValue(value);
  return time === undefined
    ? "字段无效（未展示）"
    : new Date(time)
        .toISOString()
        .replace("T", " ")
        .replace(/\.\d{3}Z$/, " UTC");
}
export function jobDatasets(value: unknown): string[] | undefined {
  if (!Array.isArray(value) || value.length > 11) return undefined;
  if (
    !value.every(
      (name) =>
        typeof name === "string" && Object.hasOwn(jobDatasetLabels, name),
    )
  )
    return undefined;
  return new Set(value).size === value.length ? value : undefined;
}
export function jobScope(job: JsonRecord) {
  const datasets = jobDatasets(jobRecord(job.request)?.datasets);
  return {
    datasets: datasets ?? [],
    issue: !datasets?.length
      ? "原任务未提供可确认的数据集范围；不推断为全部数据集。"
      : undefined,
  };
}
