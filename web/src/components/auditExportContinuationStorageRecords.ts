import {
  auditContinuationKey,
  auditContinuationUUID,
  continuationRecord,
} from "./auditExportContinuation";

export interface AuditContinuationPointer {
  parentID: string;
  key: string;
  bindingHash: string;
  disposition: "submitted";
  childID?: string;
}
export const maxAuditContinuationPointers = 16;
export const maxAuditContinuationRecords = 32;
export const maxAuditContinuationStorageKeys = 512;
const maxLogicalBytes = 8192;
const maxRecordBytes = 512;
const maxKeyBytes = 256;
const maxScopeBytes = 65536;
export class AuditContinuationStorageError extends Error {}
const unsafe = () =>
  new AuditContinuationStorageError(
    "续窗恢复记录冲突、损坏、旧格式或超限；保留记录，不会新建或换键。",
  );
export const auditContinuationStorageHash = (value: unknown): value is string =>
  typeof value === "string" && /^[0-9a-f]{64}$/.test(value);

export function validAuditContinuationPointer(
  value: unknown,
): value is AuditContinuationPointer {
  return (
    continuationRecord(value) &&
    auditContinuationUUID(value.parentID) &&
    value.key === auditContinuationKey(value.parentID) &&
    auditContinuationStorageHash(value.bindingHash) &&
    value.disposition === "submitted" &&
    (value.childID === undefined ||
      (auditContinuationUUID(value.childID) &&
        value.childID !== value.parentID)) &&
    Object.keys(value).every((key) =>
      ["parentID", "key", "bindingHash", "disposition", "childID"].includes(
        key,
      ),
    )
  );
}

// A record's complete identity includes binding AND child. Cooperating tabs
// can only write identical bytes to the same key; refinements/conflicts append
// different keys. No mutable per-scope array or per-parent child slot exists.
export function auditContinuationRecordKey(
  root: string,
  pointer: AuditContinuationPointer,
): string {
  return `${root}:${pointer.parentID}:${pointer.bindingHash}:${pointer.childID ?? "unknown"}`;
}
export function auditContinuationRecordRaw(
  pointer: AuditContinuationPointer,
): string {
  return JSON.stringify([
    {
      parentID: pointer.parentID,
      key: pointer.key,
      bindingHash: pointer.bindingHash,
      disposition: pointer.disposition,
      ...(pointer.childID ? { childID: pointer.childID } : {}),
    },
  ]);
}
interface StoredRecord {
  key: string;
  raw: string;
  pointer: AuditContinuationPointer;
}
export interface AuditContinuationRecords {
  records: StoredRecord[];
  pointers: AuditContinuationPointer[];
  bytes: number;
}
function decode(root: string, key: string, raw: string | null): StoredRecord {
  if (!raw || raw.length > maxRecordBytes || key.length > maxKeyBytes)
    throw unsafe();
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch {
    throw unsafe();
  }
  if (
    !Array.isArray(value) ||
    value.length !== 1 ||
    !validAuditContinuationPointer(value[0]) ||
    key !== auditContinuationRecordKey(root, value[0]) ||
    raw !== auditContinuationRecordRaw(value[0])
  )
    throw unsafe();
  return { key, raw, pointer: value[0] };
}
function merge(records: StoredRecord[]): AuditContinuationPointer[] {
  const pointers = new Map<string, AuditContinuationPointer>();
  for (const { pointer } of records) {
    const previous = pointers.get(pointer.parentID);
    if (previous && auditContinuationPointersConflict(previous, pointer))
      throw unsafe();
    if (!previous?.childID) pointers.set(pointer.parentID, pointer);
  }
  const values = [...pointers.values()].sort((a, b) =>
    a.parentID.localeCompare(b.parentID),
  );
  if (
    values.length > maxAuditContinuationPointers ||
    JSON.stringify(values).length > maxLogicalBytes
  )
    throw unsafe();
  return values;
}
export function auditContinuationPointersConflict(
  a: AuditContinuationPointer,
  b: AuditContinuationPointer,
): boolean {
  return (
    a.bindingHash !== b.bindingHash ||
    Boolean(a.childID && b.childID && a.childID !== b.childID)
  );
}
function checkFences(storage: Storage, root: string, legacy: string): void {
  // Never migrate, replace or ignore the old mutable array, even a valid [].
  // The new root itself is reserved for an immutable sticky conflict fence.
  if (storage.getItem(legacy) !== null || storage.getItem(root) !== null)
    throw unsafe();
}
export function readAuditContinuationRecords(
  storage: Storage,
  root: string,
  legacy: string,
): AuditContinuationRecords {
  checkFences(storage, root, legacy);
  const length = storage.length;
  if (!Number.isSafeInteger(length) || length > maxAuditContinuationStorageKeys)
    throw unsafe();
  const records: StoredRecord[] = [];
  const seen = new Set<string>();
  let bytes = 0;
  for (let index = 0; index < length; index++) {
    const key = storage.key(index);
    if (key === null || seen.has(key)) throw unsafe();
    seen.add(key);
    if (!key.startsWith(`${root}:`)) continue;
    if (records.length >= maxAuditContinuationRecords) throw unsafe();
    const record = decode(root, key, storage.getItem(key));
    bytes += 2 * (key.length + record.raw.length);
    if (bytes > maxScopeBytes) throw unsafe();
    records.push(record);
  }
  checkFences(storage, root, legacy);
  if (storage.length !== length) throw unsafe();
  return { records, pointers: merge(records), bytes };
}
export function auditContinuationRecordFits(
  state: AuditContinuationRecords,
  key: string,
  raw: string,
): boolean {
  return (
    state.records.length < maxAuditContinuationRecords &&
    key.length <= maxKeyBytes &&
    raw.length <= maxRecordBytes &&
    state.bytes + 2 * (key.length + raw.length) <= maxScopeBytes
  );
}
export function fenceAuditContinuationConflict(
  storage: Storage,
  root: string,
): never {
  // Only this constant disposition is ever written to the v2 root. Retain all
  // original records; a rejected conflicting binding/child stays visible after
  // reload instead of silently selecting the first/last writer.
  const raw = JSON.stringify([{ disposition: "conflict" }]);
  storage.setItem(root, raw);
  if (storage.getItem(root) !== raw) throw unsafe();
  throw unsafe();
}
