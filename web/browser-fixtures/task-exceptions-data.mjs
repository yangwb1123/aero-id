import assert from "node:assert/strict";
import { jobAPIResponse, syncJobID } from "./job-results-data.mjs";
import {
  operationAPIResponse,
  operationID,
} from "./operation-results-data.mjs";

export const exceptionFrom = "2026-10-16T00:00:00Z";
export const exceptionTo = "2026-10-17T00:00:00Z";
export const exceptionNarrowerFrom = "2026-10-16T08:00:00Z";
export const fixtureJobID = syncJobID;
export const fixtureOperationID = operationID;
export const blockedOperationScenario =
  "task-exception-operation-authorization-blocked";
export const blockedScenarioUnknownID = "01800000-0000-7000-8000-000000000008";
const firstPageIDs = Array.from(
  { length: 50 },
  (_, index) =>
    `01800000-0000-7000-8000-${(1050 - index).toString(16).padStart(12, "0")}`,
);
export const taskExceptionFirstID = firstPageIDs[0];
export const taskExceptionCursor = firstPageIDs.at(-1);
export const authorizationBlockedCursor = `authorization_blocked:${taskExceptionCursor}`;

function taskItem(id, kind) {
  return {
    id,
    kind,
    status: "unknown",
    created_at: "2026-10-16T09:00:00Z",
    updated_at: "2026-10-16T09:02:00Z",
  };
}

function blockedItem(id, status) {
  return {
    ...taskItem(id, "operation"),
    status,
    error_code:
      status === "requested"
        ? "operation.authorization_denied"
        : "operation.authorization_unavailable",
  };
}

export function taskExceptionsAPI(url, scenario) {
  const operation = scenario.startsWith("task-exception-operation");
  const blocked = scenario === blockedOperationScenario;
  if (url.pathname !== "/v1/task-exceptions") {
    if (operation) {
      const response = operationAPIResponse(
        url,
        blocked ? "operation-requested" : "operation-unknown-forward",
      );
      if (blocked && url.pathname === `/v1/operations/${operationID}`)
        response.data.error_code = "operation.authorization_denied";
      if (url.pathname === "/v1/me/capabilities")
        response.data.capabilities.push({
          name: "account.self.read",
          authorization_scope: "self",
          authorization: "allowed",
          registered: true,
          enabled: true,
          available: true,
        });
      return response;
    }
    const response = jobAPIResponse(url, "job-partial-sync");
    if (url.pathname === `/v1/sync/jobs/${syncJobID}`) {
      response.data.status = "unknown";
    }
    return response;
  }

  const params = Object.fromEntries(url.searchParams);
  const keys = ["from", "kind", "limit", "to"];
  if (params.cursor) keys.unshift("cursor");
  if (params.class) {
    assert(blocked);
    assert.equal(params.class, "authorization_blocked");
    keys.unshift("class");
  }
  assert.equal(url.searchParams.size, keys.length);
  assert.deepEqual(Object.keys(params).sort(), keys);
  const kind = operation ? "operation" : "sync_job";
  assert.equal(params.kind, kind);
  assert.equal(params.limit, "50");
  assert.equal(params.to, exceptionTo);
  if (scenario === "task-exception-dense" && params.from === exceptionFrom) {
    assert.equal(params.cursor, undefined);
    return {
      status: 400,
      error: {
        code: "task_exceptions.window_too_dense",
        message: "Synthetic dense window",
      },
    };
  }

  if (scenario === "task-exception-dense") {
    assert.equal(params.from, exceptionNarrowerFrom);
    return { data: { items: [taskItem(syncJobID, kind)], next_cursor: "" } };
  }

  assert.equal(params.from, exceptionFrom);
  if (params.class === "authorization_blocked") {
    if (params.cursor) {
      assert.equal(params.cursor, authorizationBlockedCursor);
      return {
        data: {
          items: [blockedItem(operationID, "requested")],
          next_cursor: "",
        },
      };
    }
    return {
      data: {
        items: firstPageIDs.map((id, index) =>
          blockedItem(id, index % 2 === 0 ? "waiting" : "requested"),
        ),
        next_cursor: authorizationBlockedCursor,
      },
    };
  }
  if (operation) {
    assert.equal(params.cursor, undefined);
    const id = blocked ? blockedScenarioUnknownID : operationID;
    return { data: { items: [taskItem(id, kind)], next_cursor: "" } };
  }

  if (scenario === "task-exception-wrong-kind") {
    assert.equal(params.cursor, undefined);
    return {
      data: { items: [taskItem(operationID, "operation")], next_cursor: "" },
    };
  }

  if (params.cursor) {
    assert.equal(params.cursor, taskExceptionCursor);
    return { data: { items: [taskItem(syncJobID, kind)], next_cursor: "" } };
  }
  return {
    data: {
      items: firstPageIDs.map((id) => taskItem(id, kind)),
      next_cursor: taskExceptionCursor,
    },
  };
}
