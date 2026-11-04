import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  auditContinuationHash,
  auditContinuationKey,
} from "./auditExportContinuation";
import {
  auditContinuationStorageKey,
  loadAuditContinuationPointers,
  maxAuditContinuationPointers,
  saveAuditContinuationPointer,
  type AuditContinuationPointer,
} from "./auditExportContinuationStorage";
import { testReceiptID, testScope } from "./commandTestFixtures";
const scopeHash = "a".repeat(64);
const childID = "01800000-0000-7000-8000-0000000000ab";
const pointer = (parentID = testReceiptID): AuditContinuationPointer => ({
  parentID,
  key: auditContinuationKey(parentID),
  bindingHash: "b".repeat(64),
  disposition: "submitted",
});
beforeEach(() => {
  localStorage.clear();
  vi.restoreAllMocks();
});
describe("bounded original audit-export recovery pointers", () => {
  it("stores only UUID/hash/derived key/disposition and retains a known child monotonically", () => {
    saveAuditContinuationPointer(localStorage, scopeHash, pointer());
    saveAuditContinuationPointer(localStorage, scopeHash, {
      ...pointer(),
      childID,
    });
    expect(loadAuditContinuationPointers(localStorage, scopeHash)).toEqual([
      { ...pointer(), childID },
    ]);
    expect(() =>
      saveAuditContinuationPointer(localStorage, scopeHash, pointer()),
    ).toThrow();
    expect(() =>
      saveAuditContinuationPointer(localStorage, scopeHash, {
        ...pointer(),
        childID: "01800000-0000-7000-8000-000000000099",
      }),
    ).toThrow();
    expect(() =>
      saveAuditContinuationPointer(localStorage, scopeHash, {
        ...pointer(),
        bindingHash: "c".repeat(64),
      }),
    ).toThrow();
    const raw = localStorage.getItem(auditContinuationStorageKey(scopeHash))!;
    expect(raw).not.toMatch(
      /token|cursor|confirmation|actor|tenant|content|plan/,
    );
  });
  it("hash-isolates every verified deployment/issuer/client/tenant/account dimension", async () => {
    const original: string[] = JSON.parse(testScope);
    const originalHash = await auditContinuationHash(testScope);
    saveAuditContinuationPointer(localStorage, originalHash, pointer());
    for (let i = 0; i < original.length; i++) {
      const changed = [...original];
      changed[i] += "-other";
      expect(
        loadAuditContinuationPointers(
          localStorage,
          await auditContinuationHash(JSON.stringify(changed)),
        ),
      ).toEqual([]);
    }
    expect(Object.keys(localStorage)).toEqual([
      `${auditContinuationStorageKey(originalHash)}:${testReceiptID}:${"b".repeat(64)}:unknown`,
    ]);
    expect(
      Object.keys(localStorage).map((key) => [key, localStorage.getItem(key)]),
    ).toEqual([
      [
        `${auditContinuationStorageKey(originalHash)}:${testReceiptID}:${"b".repeat(64)}:unknown`,
        JSON.stringify([pointer()]),
      ],
    ]);
    expect(JSON.stringify(Object.entries(localStorage))).not.toMatch(
      /token|cursor|confirmation|actor|tenant|content|plan/,
    );
  });
  it.each([
    "",
    "{",
    "null",
    "{}",
    "[null]",
    "x".repeat(8193),
    JSON.stringify([pointer(), pointer()]),
    JSON.stringify([{ ...pointer(), cursor: "private" }]),
    JSON.stringify([{ ...pointer(), key: "changed-key" }]),
    JSON.stringify([
      { ...pointer(), childID: "00000000-0000-0000-0000-000000000000" },
    ]),
  ])("corruption is not 'unsubmitted' %#", (raw) => {
    localStorage.setItem(auditContinuationStorageKey(scopeHash), raw);
    expect(() =>
      loadAuditContinuationPointers(localStorage, scopeHash),
    ).toThrow();
    expect(() =>
      saveAuditContinuationPointer(localStorage, scopeHash, pointer()),
    ).toThrow();
    expect(localStorage.getItem(auditContinuationStorageKey(scopeHash))).toBe(
      raw,
    );
  });
  it("refuses overflow without eviction or altering previous pointers", () => {
    for (let i = 1; i <= maxAuditContinuationPointers; i++) {
      const id = `01800000-0000-7000-8000-${i.toString(16).padStart(12, "0")}`;
      saveAuditContinuationPointer(localStorage, scopeHash, pointer(id));
    }
    const before = localStorage.getItem(auditContinuationStorageKey(scopeHash));
    expect(() =>
      saveAuditContinuationPointer(localStorage, scopeHash, pointer(childID)),
    ).toThrow();
    expect(localStorage.getItem(auditContinuationStorageKey(scopeHash))).toBe(
      before,
    );
    expect(loadAuditContinuationPointers(localStorage, scopeHash)).toHaveLength(
      16,
    );
  });
  it("propagates disabled/quota/silently dropped storage writes rather than allowing a POST", () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("SQL private");
    });
    expect(() =>
      saveAuditContinuationPointer(localStorage, scopeHash, pointer()),
    ).toThrow();
    vi.restoreAllMocks();
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => undefined);
    expect(() =>
      saveAuditContinuationPointer(localStorage, scopeHash, pointer()),
    ).toThrow();
  });
});
