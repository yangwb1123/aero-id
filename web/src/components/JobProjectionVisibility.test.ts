import { afterEach, describe, expect, it, vi } from "vitest";
import { defineComponent, h, ref, shallowRef } from "vue";
import { AeroIdClient } from "../api/aeroId";
import { projectionVisibilityCapability } from "../api/syncProjectionVisibility";
import type { CapabilityReport, JsonRecord } from "../types";
import JobDetails from "./JobDetails.vue";
import {
  commandButton,
  commandTestReport,
  flushCommandUI,
  mountCommandTest,
  testAccountID,
  testOtherAccountID,
  testReceiptID,
  testScope,
  unmountCommandTests,
} from "./commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () =>
  (await import("./commandTestFixtures")).irisCommandTestStubs(),
);
afterEach(unmountCommandTests);

const action = "核对当前本地投影";
const panel = "[data-job-projection-visibility]";
const status = "[data-job-projection-visibility-status]";
const error = "[data-job-projection-visibility-error]";
const receipt = "[data-job-summary]";
const otherJobID = "01800000-0000-7000-8000-000000000004";
const observedAt = "2026-10-16T09:04:00.123456Z";
const originalVisibility = "本次结果在当前投影中的可见性未核验";
const projectionRows = [
  {
    source: "aero-vault",
    dataset: "aero-vault.usage",
    execution_attempt: 2,
    state: "current",
  },
  {
    source: "snaplink",
    dataset: "snaplink.identity",
    execution_attempt: 1,
    state: "changed",
  },
  {
    source: "aero-im",
    dataset: "aero-im.workspaces",
    execution_attempt: 2,
    state: "missing",
  },
];

function allowedReport(
  patch: Partial<CapabilityReport["capabilities"][number]> = {},
): CapabilityReport {
  const report = commandTestReport();
  report.capabilities.push({
    name: projectionVisibilityCapability,
    registered: true,
    enabled: true,
    authorization_scope: "global",
    authorization: "allowed",
    available: true,
    ...patch,
  });
  return report;
}

function projectionResponse(
  jobId = testReceiptID,
  items = projectionRows,
): Response {
  return Response.json({
    data: {
      job_id: jobId,
      observed_at: observedAt,
      status: items.length > 0 ? "observed" : "unverified",
      items,
    },
  });
}

function mountJob(job: JsonRecord = {}) {
  const jobId = ref(testReceiptID);
  const requests: Array<{
    path: string;
    method?: string;
    signal?: AbortSignal | null;
  }> = [];
  const respond = vi.fn(async () => projectionResponse());
  const fetcher: typeof fetch = async (input, init) => {
    const url = new URL(String(input));
    requests.push({
      path: `${url.pathname}${url.search}`,
      method: init?.method,
      signal: init?.signal,
    });
    if (url.pathname.endsWith("/projection-visibility")) return respond();
    return Response.json({
      data: {
        job_id: url.pathname.split("/").pop(),
        job_type: "sync",
        status: "completed",
        account_id: testAccountID,
        tenant_id: "tenant-a",
        actor_uid: "original-initiator",
        request: { datasets: projectionRows.map((row) => row.dataset) },
        result: {
          sources: {
            "aero-vault": { status: "synced", application_outcome: "applied" },
          },
        },
        ...job,
      },
    });
  };
  const newClient = () =>
    new AeroIdClient(
      "https://accounts.example.test/v1",
      () => "projection-fixture",
      fetcher,
    );
  const client = shallowRef(newClient());
  const view = defineComponent({
    setup: () => () =>
      h(JobDetails, {
        client: client.value,
        jobId: jobId.value,
        key: jobId.value,
      }),
  });
  const mounted = mountCommandTest(
    view,
    {},
    {
      report: ref<CapabilityReport | undefined>(allowedReport()),
    },
  );
  return {
    ...mounted,
    requests,
    respond,
    jobId,
    replaceClient: () => (client.value = newClient()),
  };
}

describe("explicit local projection observation on the original job detail", () => {
  it("reads the exact endpoint on demand and leaves the original receipt distinct", async () => {
    const view = mountJob();
    await flushCommandUI();
    expect(view.respond).not.toHaveBeenCalled();
    expect(view.root.querySelector(receipt)?.textContent).toContain(
      originalVisibility,
    );
    expect(view.root.querySelector(status)).toBeNull();

    commandButton(view.root, action).click();
    await flushCommandUI();
    expect(view.requests.map(({ path, method }) => ({ path, method }))).toEqual(
      [
        { path: `/v1/sync/jobs/${testReceiptID}`, method: "GET" },
        {
          path: `/v1/sync/jobs/${testReceiptID}/projection-visibility`,
          method: "GET",
        },
      ],
    );
    const local = view.root.querySelector(status);
    expect(local?.getAttribute("data-job-projection-visibility-status")).toBe(
      "observed",
    );
    expect(local?.querySelector("time")?.getAttribute("datetime")).toBe(
      observedAt,
    );
    expect(local?.querySelectorAll("li")).toHaveLength(3);
    expect(local?.textContent).toContain("第 2 次执行 · 与原写入记录一致");
    expect(local?.textContent).toContain("与原写入记录不同");
    expect(local?.textContent).toContain("当前缺少本地投影");
    expect(local?.textContent).not.toMatch(/实时|新鲜|全部|完成/);
    expect(view.root.querySelector(receipt)?.textContent).toContain(
      originalVisibility,
    );
    expect(view.root.querySelector(receipt)?.textContent).not.toContain(
      observedAt,
    );
  });

  it("preserves unverified and only retries a failed observation on another click", async () => {
    const view = mountJob({ job_type: "reconcile" });
    view.respond.mockResolvedValueOnce(projectionResponse(testReceiptID, []));
    view.respond.mockResolvedValueOnce(projectionResponse(otherJobID));
    await flushCommandUI();
    commandButton(view.root, action).click();
    await flushCommandUI();
    expect(
      view.root
        .querySelector(status)
        ?.getAttribute("data-job-projection-visibility-status"),
    ).toBe("unverified");
    expect(view.root.querySelector(status)?.textContent).toContain(
      "没有可供核对的本地写入证据",
    );

    commandButton(view.root, action).click();
    await flushCommandUI();
    expect(view.root.querySelector(status)).toBeNull();
    expect(view.root.querySelector(error)?.textContent).toContain(
      "本地投影核对响应无效",
    );
    expect(view.respond).toHaveBeenCalledTimes(2);
    commandButton(view.root, action).click();
    await flushCommandUI();
    expect(view.respond).toHaveBeenCalledTimes(3);
    expect(view.root.querySelector(error)).toBeNull();
    expect(
      view.root
        .querySelector(status)
        ?.getAttribute("data-job-projection-visibility-status"),
    ).toBe("observed");
  });

  it.each([
    { job_type: "export" },
    { job_type: "erase" },
    { account_id: testOtherAccountID },
    { tenant_id: "tenant-b" },
    { job_id: otherJobID },
  ])("hides the action for a mismatched original job %j", async (patch) => {
    const view = mountJob(patch);
    await flushCommandUI();
    expect(view.root.querySelector(panel)).toBeNull();
    expect(view.respond).not.toHaveBeenCalled();
  });

  it.each([
    undefined,
    commandTestReport(),
    allowedReport({ authorization_scope: "self" }),
    allowedReport({ authorization: "denied", available: false }),
    { ...allowedReport(), issuer: "https://different.example" },
  ])(
    "requires a matching published global grant even for a self job",
    async (report) => {
      const view = mountJob();
      view.report.value = report;
      await flushCommandUI();
      expect(view.root.querySelector(panel)).toBeNull();
      expect(view.respond).not.toHaveBeenCalled();
    },
  );

  it.each(["scope", "permission", "job", "client", "unmount"] as const)(
    "aborts and disregards an observation after a %s change",
    async (change) => {
      const view = mountJob();
      let complete!: (response: Response) => void;
      view.respond.mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            complete = resolve;
          }),
      );
      await flushCommandUI();
      commandButton(view.root, action).click();
      await flushCommandUI();
      expect(commandButton(view.root, action).disabled).toBe(true);
      expect(view.respond).toHaveBeenCalledOnce();
      const signal = view.requests.at(-1)?.signal;
      expect(signal?.aborted).toBe(false);

      if (change === "scope")
        view.scope.value = testScope.replace("tenant-a", "tenant-b");
      if (change === "permission") view.report.value = undefined;
      if (change === "job") view.jobId.value = otherJobID;
      if (change === "client") view.replaceClient();
      if (change === "unmount") unmountCommandTests();
      await flushCommandUI();
      expect(signal?.aborted).toBe(true);

      complete(projectionResponse());
      view.scope.value = testScope;
      view.report.value = allowedReport();
      await flushCommandUI();
      expect(view.root.querySelector(status)).toBeNull();
      expect(view.root.querySelector(error)).toBeNull();
      expect(view.respond).toHaveBeenCalledOnce();
    },
  );
});
