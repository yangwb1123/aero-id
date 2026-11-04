import { computed, onBeforeUnmount, ref, shallowRef, watch } from "vue";
import type { AeroIdClient } from "../api/aeroId";
import { AeroIdError } from "../api/transport";
import type { JsonRecord } from "../types";
import { useAccountScope } from "./accountContext";
import {
  useCapabilities,
  useRefreshCapabilities,
  refreshAfterAuthorizationError,
} from "./capabilityContext";
import {
  auditContinuationAvailable,
  auditContinuationChild,
  auditContinuationContext,
  auditContinuationGuidance,
  auditContinuationHash,
  auditContinuationKey,
  auditContinuationReceipt,
  auditParentBinding,
  auditParentScope,
} from "../components/auditExportContinuation";
import {
  AuditContinuationStorageError,
  loadAuditContinuationPointer,
  loadAuditContinuationPointers,
  saveAuditContinuationPointer,
  type AuditContinuationPointer,
} from "../components/auditExportContinuationStorage";

export const auditContinuationScanPages = 3;
export const auditContinuationScanRows = 150;
interface Options {
  client(): AeroIdClient;
  parentID(): string;
  parent(): JsonRecord | undefined;
  readable(): boolean;
  blocked(): boolean;
  onBusy(value: boolean): void;
  storage?(): Storage;
}
interface Session {
  generation: number;
  scope: string;
  hash: string;
  parentID: string;
  client: AeroIdClient;
}

export function useAuditExportContinuation(options: Options) {
  const scope = useAccountScope();
  const capabilities = useCapabilities();
  const refreshCapabilities = useRefreshCapabilities();
  const pointer = shallowRef<AuditContinuationPointer>();
  const verified = shallowRef<{ id: string; status: string }>();
  const initialized = ref(false);
  const storageBlocked = ref(false);
  const busy = ref(false);
  const dialog = ref(false);
  const confirmation = ref("");
  const notice = ref("");
  const outcome = ref("unconfirmed");
  let active = true;
  let generation = 0;
  let scopeHash = "";
  let read: AbortController | undefined;
  let openedParent: JsonRecord | undefined;
  let openedGeneration = -1;
  const storage = () => options.storage?.() ?? window.localStorage;
  const current = (session: Session) =>
    active &&
    session.generation === generation &&
    session.scope === scope?.() &&
    session.parentID === options.parentID() &&
    session.client === options.client();
  function session(): Session | undefined {
    const value = scope?.();
    return initialized.value &&
      value &&
      scopeHash &&
      auditContinuationContext(value)
      ? {
          generation,
          scope: value,
          hash: scopeHash,
          parentID: options.parentID(),
          client: options.client(),
        }
      : undefined;
  }
  function setBusy(value: boolean): void {
    busy.value = value;
    options.onBusy(value);
  }
  function eligible(): boolean {
    return (
      active &&
      options.readable() &&
      !options.blocked() &&
      auditContinuationAvailable(
        options.parent(),
        options.parentID(),
        capabilities?.(),
        scope?.(),
      )
    );
  }
  const guidance = computed(() =>
    !initialized.value
      ? "恢复范围正在核实或尚未确认；暂停新创建，不把旧元数据当作授权。"
      : auditContinuationGuidance(
          options.parent(),
          options.parentID(),
          capabilities?.(),
          scope?.(),
          options.readable(),
        ),
  );
  const canCreate = computed(
    () =>
      initialized.value &&
      !storageBlocked.value &&
      !pointer.value &&
      !busy.value &&
      eligible(),
  );
  const canRecover = computed(
    () =>
      Boolean(session()) &&
      !busy.value &&
      !options.blocked() &&
      Boolean(
        pointer.value ||
        (storageBlocked.value &&
          options.readable() &&
          auditParentScope(options.parent(), options.parentID(), scope?.())),
      ),
  );

  async function initialize(): Promise<void> {
    const own = ++generation;
    read?.abort();
    read = undefined;
    // Invalidating a view is not completion of an already-admitted POST/GET.
    // Keep this mounted handler single-flight until that promise has settled.
    initialized.value = false;
    scopeHash = "";
    pointer.value = undefined;
    verified.value = undefined;
    dialog.value = false;
    confirmation.value = "";
    notice.value = "";
    outcome.value = "unconfirmed";
    storageBlocked.value = false;
    const value = scope?.();
    if (!auditContinuationContext(value)) return;
    try {
      const hash = await auditContinuationHash(value!);
      if (!active || own !== generation || value !== scope?.()) return;
      scopeHash = hash;
      pointer.value = loadAuditContinuationPointers(storage(), hash).find(
        (item) => item.parentID === options.parentID(),
      );
      if (pointer.value) {
        outcome.value = "unknown";
        notice.value =
          "原父续窗提交指针已保留；尚未核实。只可显式 GET 恢复，不自动重发。";
      }
    } catch {
      if (!active || own !== generation) return;
      storageBlocked.value = true;
      notice.value =
        "恢复记录冲突、损坏、旧格式、已满或存储不可用；暂停新创建。保留原记录，不会生成新键或绕过记录采用 child。";
    } finally {
      if (active && own === generation) initialized.value = true;
    }
  }
  watch(
    [
      options.client,
      () => scope?.(),
      options.parentID,
      () => capabilities?.()?.home_region,
      () => capabilities?.()?.local_region,
    ],
    () => void initialize(),
    { immediate: true, flush: "sync" },
  );
  onBeforeUnmount(() => {
    active = false;
    generation++;
    read?.abort();
    options.onBusy(false);
  });

  function open(): void {
    if (!active || !canCreate.value) return;
    openedParent = options.parent();
    openedGeneration = generation;
    confirmation.value = "";
    dialog.value = true;
  }
  function confirmed(session: Session, parent: JsonRecord): boolean {
    return (
      current(session) &&
      eligible() &&
      options.parent() === parent &&
      parent === openedParent &&
      openedGeneration === generation &&
      dialog.value &&
      confirmation.value === session.parentID
    );
  }
  function failed(reason: unknown, creating: boolean): void {
    const denied =
      reason instanceof AeroIdError && [401, 403].includes(reason.status);
    outcome.value = denied ? "denied" : creating ? "unknown" : "failed";
    notice.value = denied
      ? "当前请求被拒绝；保留原父/原键与恢复入口，不自动重发。后端仍核当前身份与权限。"
      : creating
        ? "创建结果未知或回执无效；可能已准入。保留原父与原键，仅 GET 核实，不重新提交。"
        : "原任务读取故障或绑定未确认；保留原指针，仅可显式 GET 重试，不证明未创建。";
    refreshAfterAuthorizationError(reason, refreshCapabilities);
  }
  function remember(session: Session, next: AuditContinuationPointer): void {
    // Also retain a valid late POST receipt in its OLD scope after unmount.
    // This is pointer persistence, not adoption or a command in the new view.
    saveAuditContinuationPointer(storage(), session.hash, next);
    if (current(session)) pointer.value = next;
  }
  async function verify(
    session: Session,
    original: AuditContinuationPointer,
    signal: AbortSignal,
  ): Promise<void> {
    const value = await session.client.getSyncJob(original.childID!, signal);
    if (!current(session) || signal.aborted) return;
    if (
      !auditContinuationChild(
        value,
        session.parentID,
        session.scope,
        original.childID,
      ) ||
      (await auditParentBinding(value, session.parentID)) !==
        original.bindingHash
    )
      throw new Error("invalid child binding");
    if (!current(session) || signal.aborted) return;
    loadAuditContinuationPointer(storage(), session.hash, original);
    verified.value = { id: original.childID!, status: value.status as string };
    outcome.value = "verified";
    notice.value =
      "已核实原父绑定的下一窗口任务；回执不是制品可用性或全量完成证明。请进入原任务详情。";
    dialog.value = false;
  }
  async function withRead(
    session: Session,
    run: (signal: AbortSignal) => Promise<void>,
  ): Promise<void> {
    const controller = new AbortController();
    read = controller;
    const timeout = window.setTimeout(() => controller.abort(), 15_000);
    try {
      await run(controller.signal);
      if (current(session) && controller.signal.aborted)
        throw new AeroIdError(0, "network.timeout", "原续窗只读核实超时");
    } finally {
      window.clearTimeout(timeout);
      if (current(session) && read === controller) read = undefined;
    }
  }
  async function create(): Promise<void> {
    const own = session();
    const parent = options.parent();
    if (
      !own ||
      !parent ||
      busy.value ||
      !canCreate.value ||
      !confirmed(own, parent)
    )
      return;
    setBusy(true);
    try {
      const bindingHash = await auditParentBinding(parent, own.parentID);
      if (!confirmed(own, parent)) return;
      let existing: AuditContinuationPointer | undefined;
      try {
        existing = loadAuditContinuationPointers(storage(), own.hash).find(
          (item) => item.parentID === own.parentID,
        );
      } catch {
        storageBlocked.value = true;
        notice.value = "恢复存储已损坏或不可读；未发送 POST，只能 GET 核实。";
        return;
      }
      if (existing) {
        pointer.value = existing;
        notice.value = "原父已有提交指针；只可 GET 恢复，不重发 POST。";
        return;
      }
      const original: AuditContinuationPointer = {
        parentID: own.parentID,
        key: auditContinuationKey(own.parentID),
        bindingHash,
        disposition: "submitted",
      };
      try {
        remember(own, original);
      } catch {
        storageBlocked.value = true;
        notice.value =
          "续窗指针未能保存；未发送 POST。只可 GET 核实原父，不会换键。";
        return;
      }
      if (!confirmed(own, parent)) return;
      outcome.value = "unknown";
      notice.value = "原父续窗已提交，结果尚未核实；关闭或取消读取不等于回滚。";
      const receipt = await own.client.compliance.createAuditExportContinuation(
        own.parentID,
      );
      const childID = auditContinuationReceipt(receipt, own.parentID);
      if (!childID) throw new Error("invalid receipt");
      const known = { ...original, childID };
      try {
        remember(own, known);
      } catch (reason) {
        if (current(own)) {
          pointer.value = known;
          storageBlocked.value = true;
          notice.value =
            reason instanceof AuditContinuationStorageError
              ? "恢复记录冲突、损坏或超限；原记录保留，不采用任一 child，不重新创建。"
              : "已知 child 指针保存失败；本页仅 GET 原 child，刷新后按原父有界恢复，不重新创建。";
        }
        return;
      }
      if (current(own))
        await withRead(own, (signal) => verify(own, known, signal));
    } catch (reason) {
      if (current(own)) failed(reason, true);
    } finally {
      if (active) setBusy(false);
    }
  }

  async function find(
    session: Session,
    original: AuditContinuationPointer,
    signal: AbortSignal,
  ): Promise<void> {
    let cursor: string | undefined;
    const seen = new Set<string>();
    for (let page = 0; page < auditContinuationScanPages; page++) {
      const result = await session.client.listSyncJobs(cursor, signal);
      if (!current(session) || signal.aborted) return;
      if (
        result.items.length > 50 ||
        (result.nextCursor !== undefined && result.nextCursor.length > 2048)
      )
        throw new Error("invalid page budget");
      const matches = result.items.filter(
        (item) =>
          item.idempotency_key === original.key ||
          (item.request &&
            typeof item.request === "object" &&
            (item.request as JsonRecord).audit_export_continuation_job_id ===
              session.parentID),
      );
      if (matches.length > 1) throw new Error("ambiguous continuation");
      if (matches.length) {
        const value = matches[0];
        if (
          !auditContinuationChild(value, session.parentID, session.scope) ||
          (await auditParentBinding(value, session.parentID)) !==
            original.bindingHash
        )
          throw new Error("invalid recovered binding");
        if (!current(session) || signal.aborted) return;
        const known = { ...original, childID: value.job_id as string };
        // Storage failure must not turn a now-known child back into a list scan.
        pointer.value = known;
        try {
          remember(session, known);
        } catch (reason) {
          storageBlocked.value = true;
          if (reason instanceof AuditContinuationStorageError) throw reason;
        }
        await verify(session, known, signal);
        return;
      }
      if (!result.nextCursor) {
        outcome.value = result.items.length ? "not_found" : "empty";
        notice.value =
          "本次有界列表查询未找到原父的可见 child（可能为空）；不证明未创建或来源无后续。保留原键，不自动 POST。";
        return;
      }
      if (seen.has(result.nextCursor)) throw new Error("stalled cursor");
      seen.add(result.nextCursor);
      cursor = result.nextCursor;
    }
    outcome.value = "limit";
    notice.value =
      "已达到扫描上限：最多3页 / 150条；后续未覆盖，不证明未创建。保留原父与原键，不自动继续或 POST。";
  }
  async function recover(): Promise<void> {
    const own = session();
    if (!own || !canRecover.value || !active) return;
    setBusy(true);
    verified.value = undefined;
    outcome.value = "unknown";
    notice.value = "正在仅 GET 核实原父续窗；不提交、不回滚，也不延长原期限。";
    try {
      let original = pointer.value;
      if (!original) {
        const parent = options.parent();
        if (
          !options.readable() ||
          !auditParentScope(parent, own.parentID, own.scope)
        )
          return;
        original = {
          parentID: own.parentID,
          key: auditContinuationKey(own.parentID),
          bindingHash: await auditParentBinding(parent, own.parentID),
          disposition: "submitted",
        };
      }
      if (!current(own)) return;
      // Another tab may already know the child; never downgrade a known ID.
      let stored: AuditContinuationPointer | undefined;
      try {
        stored = loadAuditContinuationPointers(storage(), own.hash).find(
          (item) => item.parentID === own.parentID,
        );
      } catch (reason) {
        storageBlocked.value = true;
        throw reason;
      }
      if (
        stored &&
        (stored.bindingHash !== original.bindingHash ||
          (stored.childID &&
            original.childID &&
            stored.childID !== original.childID))
      )
        throw new Error("conflicting pointer");
      if (stored?.childID) original = stored;
      pointer.value = original;
      const target = original;
      await withRead(own, (signal) =>
        target.childID
          ? verify(own, target, signal)
          : find(own, target, signal),
      );
    } catch (reason) {
      if (current(own)) failed(reason, false);
    } finally {
      if (active) setBusy(false);
    }
  }
  return {
    pointer,
    verified,
    initialized,
    storageBlocked,
    busy,
    dialog,
    confirmation,
    notice,
    outcome,
    canCreate,
    canRecover,
    guidance,
    open,
    create,
    recover,
  };
}
