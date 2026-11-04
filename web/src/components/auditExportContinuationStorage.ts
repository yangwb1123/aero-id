import {
  AuditContinuationStorageError,
  auditContinuationPointersConflict,
  auditContinuationRecordFits,
  auditContinuationRecordKey,
  auditContinuationRecordRaw,
  auditContinuationStorageHash,
  fenceAuditContinuationConflict,
  maxAuditContinuationPointers,
  readAuditContinuationRecords,
  validAuditContinuationPointer,
  type AuditContinuationPointer,
} from "./auditExportContinuationStorageRecords";

export {
  AuditContinuationStorageError,
  maxAuditContinuationPointers,
  type AuditContinuationPointer,
} from "./auditExportContinuationStorageRecords";

export function auditContinuationStorageKey(scopeHash: string): string {
  if (!auditContinuationStorageHash(scopeHash))
    throw new AuditContinuationStorageError("续窗恢复范围无效；未发送新命令。");
  return `aero-id:audit-export-continuation:v2:${scopeHash}`;
}
function records(storage: Storage, scopeHash: string) {
  return readAuditContinuationRecords(
    storage,
    auditContinuationStorageKey(scopeHash),
    `aero-id:audit-export-continuation:v1:${scopeHash}`,
  );
}
export function loadAuditContinuationPointers(
  storage: Storage,
  scopeHash: string,
): AuditContinuationPointer[] {
  return records(storage, scopeHash).pointers;
}
export function loadAuditContinuationPointer(
  storage: Storage,
  scopeHash: string,
  original: AuditContinuationPointer,
): AuditContinuationPointer | undefined {
  const stored = loadAuditContinuationPointers(storage, scopeHash).find(
    (item) => item.parentID === original.parentID,
  );
  if (stored && auditContinuationPointersConflict(stored, original))
    throw new AuditContinuationStorageError(
      "原绑定存在冲突；不采用任一 child。",
    );
  return stored;
}
export function saveAuditContinuationPointer(
  storage: Storage,
  scopeHash: string,
  pointer: AuditContinuationPointer,
): void {
  if (!validAuditContinuationPointer(pointer))
    throw new AuditContinuationStorageError("续窗指针无效；不会发送新命令。");
  const before = records(storage, scopeHash);
  const root = auditContinuationStorageKey(scopeHash);
  const previous = before.pointers.find(
    (item) => item.parentID === pointer.parentID,
  );
  if (previous && auditContinuationPointersConflict(previous, pointer))
    fenceAuditContinuationConflict(storage, root);
  if (previous?.childID && !pointer.childID)
    throw new AuditContinuationStorageError(
      "已知 child 不可回退；只可 GET 原任务。",
    );
  const key = auditContinuationRecordKey(root, pointer);
  const raw = auditContinuationRecordRaw(pointer);
  if (before.records.some((item) => item.key === key)) return;
  if (
    (!previous && before.pointers.length >= maxAuditContinuationPointers) ||
    !auditContinuationRecordFits(before, key, raw)
  )
    throw new AuditContinuationStorageError("续窗恢复记录已满；未发送新命令。");
  // This is an immutable fact, NOT a CAS, lock, transaction or capacity claim.
  // A competing writer can add a fact but cannot overwrite this or another
  // parent's fact. Over-budget/concurrent conflicts are retained and fail closed.
  storage.setItem(key, raw);
  if (storage.getItem(key) !== raw)
    throw new AuditContinuationStorageError(
      "无法确认续窗指针已保存；未发送新命令。",
    );
  const saved = records(storage, scopeHash).pointers.find(
    (item) => item.parentID === pointer.parentID,
  );
  if (!saved || saved.childID !== pointer.childID)
    throw new AuditContinuationStorageError(
      "恢复状态已变化；只可 GET 核实原任务。",
    );
}
