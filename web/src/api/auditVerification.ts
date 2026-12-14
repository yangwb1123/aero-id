import {
  AeroIdError,
  requireDataEnvelope,
  type AeroIdTransport,
} from "./transport";

const defaultLimit = 50;
const maxLimit = 100;
const maxCursorBytes = 8192;
const maxSequence = 9223372036854775807n;
const encoder = new TextEncoder();
const canonicalUUID = /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/u;
const nilUUID = "00000000-0000-0000-0000-000000000000";
const recordHash = /^[a-f0-9]{64}$/u;

export interface AuditVerificationEndpoint {
  readonly id: string;
  readonly chain_sequence: string;
  readonly record_hash: string;
  readonly signature_version: 0 | 1;
}

export interface AuditVerificationPage {
  readonly source: string;
  readonly partition: string;
  readonly head: AuditVerificationEndpoint;
  readonly last: AuditVerificationEndpoint;
  readonly page_start_sequence: string;
  readonly page_count: string;
  readonly verified_count: string;
  readonly limit: number;
  readonly next_cursor: string;
  readonly complete: boolean;
  readonly verified: boolean;
  readonly empty: boolean;
  readonly status: "empty" | "in_progress" | "verified";
}

export type AuditVerificationInput =
  | { source: string; partition: string; tenantID: string; limit?: number }
  | { previous: AuditVerificationPage };

interface Selection {
  source: string;
  partition: string;
  limit: number;
  previous?: AuditVerificationPage;
}

function invalidResponse(): never {
  throw new AeroIdError(0, "response.invalid", "审计核验页响应无效");
}

function invalidInput(): never {
  throw new AeroIdError(
    0,
    "audit.verification_input_invalid",
    "审计核验的来源、分区或页参数无效",
  );
}

function fitsUTF8(value: unknown, maxBytes: number): value is string {
  return (
    typeof value === "string" &&
    value.length <= maxBytes &&
    !/\p{Cs}/u.test(value) &&
    encoder.encode(value).length <= maxBytes
  );
}

export function auditVerificationSelector(
  value: unknown,
  maxBytes: number,
): value is string {
  return (
    fitsUTF8(value, maxBytes) &&
    value.length > 0 &&
    !/^\p{White_Space}|\p{White_Space}$|\p{Cc}/u.test(value)
  );
}

export function auditVerificationPartition(
  canonicalPartition: unknown,
  tenantID: unknown,
): string | undefined {
  if (!auditVerificationSelector(tenantID, 128)) return undefined;
  const prefix = `${tenantID}:`;
  if (
    typeof canonicalPartition !== "string" ||
    !canonicalPartition.startsWith(prefix)
  )
    return undefined;
  const partition = canonicalPartition.slice(prefix.length);
  return auditVerificationSelector(partition, 256) ? partition : undefined;
}

function validLimit(value: unknown): value is number {
  return (
    typeof value === "number" &&
    Number.isInteger(value) &&
    value >= 1 &&
    value <= maxLimit
  );
}

function decimal(value: unknown): string {
  if (
    typeof value !== "string" ||
    !/^(?:0|[1-9][0-9]{0,18})$/u.test(value) ||
    BigInt(value) > maxSequence
  )
    invalidResponse();
  return value;
}

function endpoint(value: unknown): AuditVerificationEndpoint {
  if (!value || typeof value !== "object" || Array.isArray(value))
    invalidResponse();
  const { id, chain_sequence, record_hash, signature_version } =
    value as Record<string, unknown>;
  const sequence = decimal(chain_sequence);
  if (sequence === "0") {
    if (id !== "" || record_hash !== "" || signature_version !== 0)
      invalidResponse();
  } else if (
    typeof id !== "string" ||
    !canonicalUUID.test(id) ||
    id === nilUUID ||
    typeof record_hash !== "string" ||
    !recordHash.test(record_hash) ||
    (signature_version !== 0 && signature_version !== 1)
  ) {
    invalidResponse();
  }
  return { id, chain_sequence: sequence, record_hash, signature_version };
}

function sameEndpoint(
  a: AuditVerificationEndpoint,
  b: AuditVerificationEndpoint,
): boolean {
  return (
    a.id === b.id &&
    a.chain_sequence === b.chain_sequence &&
    a.record_hash === b.record_hash &&
    a.signature_version === b.signature_version
  );
}

function readPage(value: unknown): AuditVerificationPage {
  const data = requireDataEnvelope(value);
  const {
    source,
    partition,
    limit,
    next_cursor,
    complete,
    verified,
    empty,
    status,
  } = data;
  if (
    !auditVerificationSelector(source, 128) ||
    !auditVerificationSelector(partition, 385) ||
    !validLimit(limit) ||
    !fitsUTF8(next_cursor, maxCursorBytes) ||
    typeof complete !== "boolean" ||
    typeof verified !== "boolean" ||
    typeof empty !== "boolean" ||
    (status !== "empty" && status !== "in_progress" && status !== "verified")
  )
    invalidResponse();
  return {
    source,
    partition,
    head: endpoint(data.head),
    last: endpoint(data.last),
    page_start_sequence: decimal(data.page_start_sequence),
    page_count: decimal(data.page_count),
    verified_count: decimal(data.verified_count),
    limit,
    next_cursor,
    complete,
    verified,
    empty,
    status,
  };
}

function validateDisposition(page: AuditVerificationPage): void {
  const intermediate = page.status === "in_progress";
  if (
    page.empty !== (page.status === "empty") ||
    page.complete !== !intermediate ||
    page.verified !== (page.status === "verified") ||
    Boolean(page.next_cursor) !== intermediate ||
    (intermediate && page.page_count !== String(page.limit))
  ) {
    invalidResponse();
  }
}

function validateEmptyPage(
  page: AuditVerificationPage,
  previous?: AuditVerificationPage,
): void {
  if (
    previous ||
    page.page_start_sequence !== "0" ||
    page.page_count !== "0" ||
    page.verified_count !== "0" ||
    page.head.chain_sequence !== "0" ||
    page.last.chain_sequence !== "0"
  )
    invalidResponse();
}

function validatePageProgress(
  page: AuditVerificationPage,
  previous?: AuditVerificationPage,
): void {
  // Never round the server's int64 values through Number.
  const start = BigInt(page.page_start_sequence);
  const count = BigInt(page.page_count);
  const verifiedCount = BigInt(page.verified_count);
  const head = BigInt(page.head.chain_sequence);
  const previousCount = BigInt(previous?.verified_count ?? "0");
  if (start !== previousCount + 1n || count < 1n || count > BigInt(page.limit))
    invalidResponse();
  if (
    start + count - 1n !== verifiedCount ||
    page.last.chain_sequence !== page.verified_count ||
    verifiedCount > head ||
    page.last.signature_version > page.head.signature_version
  )
    invalidResponse();
  if (page.complete) {
    if (!sameEndpoint(page.last, page.head)) invalidResponse();
  } else if (verifiedCount === head || page.last.id === page.head.id) {
    invalidResponse();
  }
}

function validateSelection(
  page: AuditVerificationPage,
  target: Selection,
): void {
  if (
    page.source !== target.source ||
    page.partition !== target.partition ||
    page.limit !== target.limit
  )
    invalidResponse();
  const previous = target.previous;
  if (
    previous &&
    (!sameEndpoint(page.head, previous.head) ||
      page.last.signature_version < previous.last.signature_version ||
      page.last.id === previous.last.id ||
      page.next_cursor === previous.next_cursor)
  )
    invalidResponse();
}

export async function readAuditVerificationPage(
  transport: AeroIdTransport,
  input: AuditVerificationInput,
  signal?: AbortSignal,
): Promise<AuditVerificationPage> {
  let target: Selection;
  let query:
    | { cursor: string }
    | { source: string; partition: string; limit: number | undefined };
  if ("previous" in input) {
    const previous = readPage({ data: input.previous });
    validateDisposition(previous);
    if (previous.status !== "in_progress") invalidInput();
    target = {
      source: previous.source,
      partition: previous.partition,
      limit: previous.limit,
      previous,
    };
    query = { cursor: previous.next_cursor };
  } else {
    const { source, partition, tenantID, limit } = input;
    if (
      !auditVerificationSelector(source, 128) ||
      !auditVerificationSelector(partition, 256) ||
      !auditVerificationSelector(tenantID, 128) ||
      (limit !== undefined && !validLimit(limit))
    )
      invalidInput();
    target = {
      source,
      partition: `${tenantID}:${partition}`,
      limit: limit ?? defaultLimit,
    };
    query = { source, partition, limit };
  }
  const page = readPage(
    await transport.request("GET", "/audit/verify-page", { query, signal }),
  );
  validateSelection(page, target);
  validateDisposition(page);
  if (page.empty) validateEmptyPage(page, target.previous);
  else validatePageProgress(page, target.previous);
  return page;
}
