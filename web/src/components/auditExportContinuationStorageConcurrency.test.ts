import { describe, expect, it, vi } from "vitest";
import { auditContinuationKey } from "./auditExportContinuation";
import {
  auditContinuationStorageKey,
  loadAuditContinuationPointers as load,
  saveAuditContinuationPointer as save,
  type AuditContinuationPointer,
} from "./auditExportContinuationStorage";
import {
  maxAuditContinuationPointers,
  maxAuditContinuationRecords,
  maxAuditContinuationStorageKeys,
} from "./auditExportContinuationStorageRecords";

const scope = "a".repeat(64);
const parentA = "01800000-0000-7000-8000-000000000001";
const parentB = "01800000-0000-7000-8000-000000000002";
const child = "01800000-0000-7000-8000-000000000003";
const pointer = (
  parentID: string,
  childID?: string,
): AuditContinuationPointer => ({
  parentID,
  key: auditContinuationKey(parentID),
  bindingHash: "b".repeat(64),
  disposition: "submitted",
  ...(childID ? { childID } : {}),
});

// Tab A has completed its atomic read and captured the old result. Tab B
// completes its entire save/readback before A receives that captured result.
// This is the historical schedule, not two sequential save calls.
function sharedStorage() {
  const records = new Map<string, string>();
  let paused: (() => void) | undefined;
  let pausedWrite: (() => void) | undefined;
  const storage = {
    get length() {
      return records.size;
    },
    key: (index: number) => [...records.keys()][index] ?? null,
    getItem(key: string) {
      const captured = records.get(key) ?? null;
      const callback = paused;
      paused = undefined;
      callback?.();
      return captured;
    },
    setItem(key: string, value: string) {
      const callback = pausedWrite;
      pausedWrite = undefined;
      callback?.();
      records.set(key, value);
    },
    removeItem: (key: string) => records.delete(key),
    clear: () => records.clear(),
  } as Storage;
  return {
    storage,
    pauseAfterRead(callback: () => void) {
      paused = callback;
    },
    pauseBeforeWrite(callback: () => void) {
      pausedWrite = callback;
    },
    entries: () => [...records.entries()],
  };
}

function attempt(run: () => void) {
  try {
    run();
  } catch (reason) {
    expect(reason).toBeInstanceOf(Error);
  }
}

describe("actual cross-tab stale-read interleavings", () => {
  it("retains B's successful different-parent commit after A resumes its captured old read", () => {
    const shared = sharedStorage();
    let bCommitted = false;
    shared.pauseAfterRead(() => {
      save(shared.storage, scope, pointer(parentB));
      expect(load(shared.storage, scope)).toEqual([pointer(parentB)]);
      bCommitted = true;
    });
    attempt(() => save(shared.storage, scope, pointer(parentA)));
    expect(bCommitted).toBe(true);
    expect(load(shared.storage, scope)).toEqual(
      expect.arrayContaining([pointer(parentB)]),
    );
  });
  it("never regresses B's successful known child when A resumes its stale unknown save", () => {
    const shared = sharedStorage();
    save(shared.storage, scope, pointer(parentA));
    let bCommitted = false;
    shared.pauseAfterRead(() => {
      save(shared.storage, scope, pointer(parentA, child));
      expect(load(shared.storage, scope)).toEqual([pointer(parentA, child)]);
      bCommitted = true;
    });
    attempt(() => save(shared.storage, scope, pointer(parentA)));
    expect(bCommitted).toBe(true);
    expect(load(shared.storage, scope)).toEqual([pointer(parentA, child)]);
  });
  it.each(["different-parent", "known-child"])(
    "also preserves B when interleaved AFTER A's entire preflight: %s",
    (kind) => {
      const shared = sharedStorage();
      const b =
        kind === "different-parent"
          ? pointer(parentB)
          : pointer(parentA, child);
      let committed = false;
      shared.pauseBeforeWrite(() => {
        save(shared.storage, scope, b);
        expect(load(shared.storage, scope)).toEqual([b]);
        committed = true;
      });
      attempt(() => save(shared.storage, scope, pointer(parentA)));
      expect(committed).toBe(true);
      expect(load(shared.storage, scope)).toEqual(expect.arrayContaining([b]));
      expect(shared.entries().map(([, raw]) => JSON.parse(raw)[0])).toEqual(
        expect.arrayContaining([b, pointer(parentA)]),
      );
    },
  );
  it.each(["binding", "child"])(
    "retains both incompatible concurrent %s facts and fails closed after reload",
    (kind) => {
      const shared = sharedStorage();
      const a = pointer(parentA, child);
      const b = {
        ...a,
        ...(kind === "binding"
          ? { bindingHash: "c".repeat(64) }
          : { childID: parentB }),
      };
      let bCommitted = false;
      shared.pauseBeforeWrite(() => {
        save(shared.storage, scope, b);
        bCommitted = true;
      });
      expect(() => save(shared.storage, scope, a)).toThrow();
      expect(bCommitted).toBe(true);
      expect(shared.entries()).toHaveLength(2);
      expect(shared.entries().map(([, raw]) => JSON.parse(raw)[0])).toEqual(
        expect.arrayContaining([a, b]),
      );
      const retained = shared.entries();
      expect(() => load(shared.storage, scope)).toThrow();
      expect(() => save(shared.storage, scope, pointer(parentB))).toThrow();
      expect(shared.entries()).toEqual(retained);
    },
  );
  it("makes a rejected sequential child conflict sticky without replacing the original", () => {
    const shared = sharedStorage();
    save(shared.storage, scope, pointer(parentA, child));
    const original = shared.entries()[0];
    expect(() =>
      save(shared.storage, scope, pointer(parentA, parentB)),
    ).toThrow();
    expect(shared.entries()).toContainEqual(original);
    expect(shared.storage.getItem(auditContinuationStorageKey(scope))).toBe(
      JSON.stringify([{ disposition: "conflict" }]),
    );
    expect(() => load(shared.storage, scope)).toThrow();
  });
});

const numberedParent = (index: number) =>
  `01800000-0000-7000-8000-${index.toString(16).padStart(12, "0")}`;

describe("bounded append-only recovery storage failure modes", () => {
  it("fits all 16 parents and their 16 known refinements in the explicit record and byte budgets", () => {
    const shared = sharedStorage();
    for (let i = 1; i <= maxAuditContinuationPointers; i++) {
      save(shared.storage, scope, pointer(numberedParent(i)));
      save(
        shared.storage,
        scope,
        pointer(numberedParent(i), numberedParent(i + 100)),
      );
    }
    expect(load(shared.storage, scope)).toHaveLength(16);
    expect(load(shared.storage, scope).every((item) => item.childID)).toBe(
      true,
    );
    expect(shared.entries()).toHaveLength(maxAuditContinuationRecords);
    expect(
      JSON.stringify(load(shared.storage, scope)).length,
    ).toBeLessThanOrEqual(8192);
    expect(
      shared
        .entries()
        .reduce(
          (bytes, [key, raw]) => bytes + 2 * (key.length + raw.length),
          0,
        ),
    ).toBeLessThanOrEqual(65536);
    expect(JSON.stringify(shared.entries())).not.toMatch(
      /token|cursor|confirmation|actor|tenant|content|plan/,
    );
  });
  it("concurrent admission at parent capacity retains EVERY written fact and blocks further commands, not an empty/unsubmitted result", () => {
    const shared = sharedStorage();
    for (let i = 1; i < maxAuditContinuationPointers; i++) {
      save(shared.storage, scope, pointer(numberedParent(i)));
    }
    const original = shared.entries();
    let bCommitted = false;
    shared.pauseBeforeWrite(() => {
      save(shared.storage, scope, pointer(numberedParent(17)));
      expect(load(shared.storage, scope)).toHaveLength(16);
      bCommitted = true;
    });
    expect(() =>
      save(shared.storage, scope, pointer(numberedParent(16))),
    ).toThrow();
    expect(bCommitted).toBe(true);
    expect(shared.entries()).toHaveLength(17);
    expect(shared.entries()).toEqual(expect.arrayContaining(original));
    expect(shared.entries().map(([, raw]) => JSON.parse(raw)[0])).toEqual(
      expect.arrayContaining([
        pointer(numberedParent(16)),
        pointer(numberedParent(17)),
      ]),
    );
    const retained = shared.entries();
    expect(() => load(shared.storage, scope)).toThrow();
    expect(() =>
      save(shared.storage, scope, pointer(numberedParent(18))),
    ).toThrow();
    expect(shared.entries()).toEqual(retained);
  });
  it("bounds GLOBAL key enumeration and retains pointers when unrelated browser storage exceeds that budget", () => {
    const shared = sharedStorage();
    save(shared.storage, scope, pointer(parentA, child));
    for (let i = 1; i < maxAuditContinuationStorageKeys; i++) {
      shared.storage.setItem(`unrelated:${i}`, "fixture");
    }
    expect(load(shared.storage, scope)).toEqual([pointer(parentA, child)]);
    shared.storage.setItem("unrelated:overflow", "fixture");
    const keys = vi.spyOn(shared.storage, "key");
    const retained = shared.entries();
    expect(() => load(shared.storage, scope)).toThrow();
    expect(() => save(shared.storage, scope, pointer(parentB))).toThrow();
    expect(keys).not.toHaveBeenCalled();
    expect(shared.entries()).toEqual(retained);
  });
  it.each(["[]", JSON.stringify([pointer(parentA)]), "{"])(
    "never ignores or overwrites a legacy v1 record: %s",
    (raw) => {
      const shared = sharedStorage();
      const legacy = `aero-id:audit-export-continuation:v1:${scope}`;
      shared.storage.setItem(legacy, raw);
      expect(() => load(shared.storage, scope)).toThrow();
      expect(() => save(shared.storage, scope, pointer(parentB))).toThrow();
      expect(shared.entries()).toEqual([[legacy, raw]]);
    },
  );
  it.each([
    "{",
    "x".repeat(513),
    JSON.stringify([{ ...pointer(parentA), cursor: "private" }]),
  ])(
    "preserves corrupt/oversized/new-layout records and blocks load/save %#",
    (raw) => {
      const shared = sharedStorage();
      save(shared.storage, scope, pointer(parentA));
      const key = shared.entries()[0][0];
      shared.storage.setItem(key, raw);
      expect(() => load(shared.storage, scope)).toThrow();
      expect(() => save(shared.storage, scope, pointer(parentB))).toThrow();
      expect(shared.entries()).toEqual([[key, raw]]);
    },
  );
  it.each(["quota", "dropped"])(
    "does not erase an existing known child/other scope when a new write is %s",
    (kind) => {
      const shared = sharedStorage();
      save(shared.storage, scope, pointer(parentA, child));
      save(shared.storage, "c".repeat(64), pointer(parentB));
      const retained = shared.entries();
      const writes = vi
        .spyOn(shared.storage, "setItem")
        .mockImplementation(() => {
          if (kind === "quota") throw new Error("QuotaExceededError fixture");
        });
      expect(() => save(shared.storage, scope, pointer(parentB))).toThrow();
      expect(shared.entries()).toEqual(retained);
      expect(load(shared.storage, scope)).toEqual([pointer(parentA, child)]);
      expect(load(shared.storage, "c".repeat(64))).toEqual([pointer(parentB)]);
      writes.mockRestore();
    },
  );
  it("disabled reads fail closed, without rewriting any persisted record", () => {
    const shared = sharedStorage();
    save(shared.storage, scope, pointer(parentA, child));
    const retained = shared.entries();
    vi.spyOn(shared.storage, "getItem").mockImplementation(() => {
      throw new Error("SecurityError fixture");
    });
    expect(() => load(shared.storage, scope)).toThrow();
    expect(() => save(shared.storage, scope, pointer(parentB))).toThrow();
    expect(shared.entries()).toEqual(retained);
  });
  it("keeps interleaved scopes isolated with no in-memory lock or shared mutable slot", () => {
    const shared = sharedStorage();
    const otherScope = "c".repeat(64);
    shared.pauseBeforeWrite(() =>
      save(shared.storage, otherScope, pointer(parentB, child)),
    );
    save(shared.storage, scope, pointer(parentA));
    expect(load(shared.storage, scope)).toEqual([pointer(parentA)]);
    expect(load(shared.storage, otherScope)).toEqual([pointer(parentB, child)]);
  });
});
