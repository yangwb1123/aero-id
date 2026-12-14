import type { JsonRecord, PageData } from "../types";
import {
  AeroIdError,
  AeroIdTransport,
  requireDataEnvelope as dataOf,
} from "./transport";
import {
  callbackReadID,
  parseCallbackDeadLetterPage,
  parseCallbackDelivery,
  parseCallbackDeliveryPage,
  type CallbackDelivery,
  type CallbackDeliveryStatusFilter,
} from "./callbackDelivery";
import {
  readCallbackSubscriptionDeliveryState,
  updateCallbackSubscriptionDeliveryState,
  type CallbackSubscriptionDeliveryState,
} from "./callbackDeliveryControl";

export interface CallbackCreateInput {
  endpoint: string;
  eventTypes: string[];
}

export interface CallbackRegistration {
  subscription: JsonRecord;
  secret?: string;
}

function isRecord(value: unknown): value is JsonRecord {
  return Boolean(value) && typeof value === "object" && !Array.isArray(value);
}

function subscriptions(value: unknown): JsonRecord[] {
  return Array.isArray(value) ? value.filter(isRecord) : [];
}

export class CallbackClient {
  constructor(private readonly transport: AeroIdTransport) {}

  async list(
    cursor?: string,
    signal?: AbortSignal,
  ): Promise<PageData<JsonRecord>> {
    const data = dataOf(
      await this.transport.request("GET", "/admin/callback-subscriptions", {
        query: { cursor, limit: 50 },
        signal,
      }),
    );
    return {
      items: subscriptions(data.subscriptions),
      nextCursor:
        typeof data.next_cursor === "string" ? data.next_cursor : undefined,
    };
  }

  getSubscriptionDeliveryState(
    subscriptionID: string,
    signal?: AbortSignal,
  ): Promise<CallbackSubscriptionDeliveryState> {
    return readCallbackSubscriptionDeliveryState(
      this.transport,
      subscriptionID,
      signal,
    );
  }

  updateSubscriptionDeliveryState(
    original: CallbackSubscriptionDeliveryState,
    paused: boolean,
    signal?: AbortSignal,
  ): Promise<CallbackSubscriptionDeliveryState> {
    return updateCallbackSubscriptionDeliveryState(
      this.transport,
      original,
      paused,
      signal,
    );
  }

  async listDeliveries(
    subscriptionID: string,
    options: {
      cursor?: string;
      status?: CallbackDeliveryStatusFilter;
      signal?: AbortSignal;
    } = {},
  ): Promise<PageData<CallbackDelivery>> {
    const id = callbackReadID(subscriptionID);
    const cursor = options.cursor ? callbackReadID(options.cursor) : undefined;
    const data = dataOf(
      await this.transport.request(
        "GET",
        `/admin/callback-subscriptions/${id}/deliveries`,
        {
          query: { cursor, status: options.status, limit: 50 },
          signal: options.signal,
        },
      ),
    );
    return parseCallbackDeliveryPage(data, id, options.status, cursor);
  }

  async getDelivery(
    subscriptionID: string,
    deliveryID: string,
    signal?: AbortSignal,
  ): Promise<CallbackDelivery> {
    const sub = callbackReadID(subscriptionID);
    const id = callbackReadID(deliveryID);
    const data = dataOf(
      await this.transport.request(
        "GET",
        `/admin/callback-subscriptions/${sub}/deliveries/${id}`,
        { signal },
      ),
    );
    return parseCallbackDelivery(data.delivery, sub, id);
  }

  async listDeadLetters(
    tenantID: string,
    options: { cursor?: string; signal?: AbortSignal } = {},
  ): Promise<PageData<CallbackDelivery>> {
    if (!tenantID || tenantID.length > 512 || tenantID.trim() !== tenantID)
      throw new AeroIdError(
        0,
        "callback.read_context_invalid",
        "当前租户未确认",
      );
    const cursor =
      options.cursor === undefined ? undefined : callbackReadID(options.cursor);
    const limit = 50;
    const data = dataOf(
      await this.transport.request(
        "GET",
        "/admin/callback-deliveries/dead-letters",
        {
          query: { cursor, limit },
          signal: options.signal,
        },
      ),
    );
    return parseCallbackDeadLetterPage(data, tenantID, limit, cursor);
  }

  async create(
    input: CallbackCreateInput,
    idempotencyKey: string,
  ): Promise<CallbackRegistration> {
    const key = idempotencyKey.trim();
    if (!key) throw new Error("Callback 注册需要幂等键");
    const data = dataOf(
      await this.transport.request("POST", "/admin/callback-subscriptions", {
        body: { endpoint: input.endpoint, event_types: input.eventTypes },
        idempotencyKey: key,
        timeoutMs: 30_000,
      }),
    );
    return {
      subscription: isRecord(data.subscription) ? data.subscription : {},
      secret:
        typeof data.secret === "string" && data.secret
          ? data.secret
          : undefined,
    };
  }

  async deleteSubscription(id: string): Promise<void> {
    await this.transport.request(
      "DELETE",
      `/admin/callback-subscriptions/${encodeURIComponent(id)}`,
    );
  }

  async replayDelivery(
    id: string,
    idempotencyKey: string,
  ): Promise<JsonRecord> {
    const key = idempotencyKey.trim();
    if (!key) throw new Error("Callback 重放需要幂等键");
    const data = dataOf(
      await this.transport.request(
        "POST",
        `/admin/callback-subscriptions/deliveries/${encodeURIComponent(id)}/replay`,
        { idempotencyKey: key },
      ),
    );
    if (data.status !== "queued")
      throw new AeroIdError(
        0,
        "response.invalid",
        "Callback 重放回执无效；保留原键，请核实原投递",
      );
    return data;
  }
}
