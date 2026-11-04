import type { JsonRecord } from "../types";
import { isTaskStatus } from "./taskStatus";
import {
  AeroIdError,
  AeroIdTransport,
  requireDataEnvelope as dataOf,
} from "./transport";

export type AuditHoldScope = "tenant" | "account" | "actor";

export interface AuditHoldInput {
  scopeType: AuditHoldScope;
  scopeID: string;
  reason: string;
  expiresAt?: string;
}

function isRecord(value: unknown): value is JsonRecord {
  return Boolean(value) && typeof value === "object" && !Array.isArray(value);
}

function requiredIdempotencyKey(value: string): string {
  const key = value.trim();
  if (!key) throw new Error("写入命令需要 Idempotency-Key");
  return key;
}

function holds(value: unknown): JsonRecord[] {
  if (!Array.isArray(value) || !value.every(isRecord))
    throw new AeroIdError(
      0,
      "response.invalid",
      "Legal Hold 列表响应无效；请显式重新读取",
    );
  return value;
}

export class ComplianceClient {
  constructor(private readonly transport: AeroIdTransport) {}

  async listHolds(signal?: AbortSignal): Promise<JsonRecord[]> {
    const data = dataOf(
      await this.transport.request("GET", "/admin/audit/holds", { signal }),
    );
    return holds(data.holds);
  }

  async putHold(
    input: AuditHoldInput,
    idempotencyKey: string,
  ): Promise<JsonRecord> {
    const key = requiredIdempotencyKey(idempotencyKey);
    return dataOf(
      await this.transport.request("POST", "/admin/audit/holds", {
        idempotencyKey: key,
        body: {
          scope_type: input.scopeType,
          scope_id: input.scopeID,
          reason: input.reason,
          expires_at: input.expiresAt,
        },
      }),
    );
  }

  async removeHold(scopeType: AuditHoldScope, scopeID: string): Promise<void> {
    await this.transport.request(
      "DELETE",
      `/admin/audit/holds/${encodeURIComponent(scopeType)}/${encodeURIComponent(scopeID)}`,
    );
  }

  async createAuditExport(idempotencyKey: string): Promise<JsonRecord> {
    const key = requiredIdempotencyKey(idempotencyKey);
    return dataOf(
      await this.transport.request("POST", "/audit/export", {
        idempotencyKey: key,
        body: { idempotency_key: key },
      }),
    );
  }

  // Separate from the initial export signature: a continuation always uses the
  // original parent and the server's durable per-parent business key.
  async createAuditExportContinuation(parentID: string): Promise<JsonRecord> {
    if (
      typeof parentID !== "string" ||
      !/^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/.test(parentID) ||
      parentID === "00000000-0000-0000-0000-000000000000"
    )
      throw new AeroIdError(
        0,
        "request.invalid",
        "审计续窗需要原父任务规范 UUID",
      );
    const key = `audit-export-continuation:${parentID}`;
    const data = dataOf(
      await this.transport.request("POST", "/audit/export", {
        idempotencyKey: key,
        body: { idempotency_key: key, continuation_job_id: parentID },
      }),
    );
    if (
      typeof data.job_id !== "string" ||
      !/^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/.test(data.job_id) ||
      data.job_id === "00000000-0000-0000-0000-000000000000" ||
      data.job_id === parentID ||
      !isTaskStatus(data.status, "job_id")
    )
      throw new AeroIdError(
        0,
        "response.invalid",
        "续窗回执无效；保留原父与原键，仅 GET 核实",
      );
    // Never expose or follow the untrusted creation response's download URL.
    return { job_id: data.job_id, status: data.status };
  }

  async runAuditAnchors(idempotencyKey: string): Promise<JsonRecord> {
    return dataOf(
      await this.transport.request("POST", "/admin/audit/anchor", {
        idempotencyKey,
        timeoutMs: 60_000,
      }),
    );
  }

  async getAuditAnchorManifest(
    source: string,
    partition: string,
  ): Promise<JsonRecord> {
    const data = dataOf(
      await this.transport.request(
        "GET",
        `/admin/audit/anchor/manifest/${encodeURIComponent(source)}/${encodeURIComponent(partition)}`,
        { timeoutMs: 30_000 },
      ),
    );
    if (
      typeof data.source !== "string" ||
      data.source !== source ||
      typeof data.partition !== "string" ||
      data.partition !== partition
    )
      throw new AeroIdError(
        0,
        "response.invalid",
        "Manifest 响应与原查询不一致；请核实原 Source/Partition",
      );
    return data;
  }
}
