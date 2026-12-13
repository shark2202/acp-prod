import { describe, expect, it } from "vitest";
import { ApiError } from "../../src/core/api";
import { friendlyError } from "../../src/core/errors";

describe("friendlyError", () => {
  it("FR-UI-TURN4 maps queue_full to human copy and retry_after", () => {
    const error = new ApiError({
      title: "Queue full",
      status: 429,
      code: "queue_full",
      detail: "32 queued",
      request_id: "req_1",
      retry_after: 15,
    });
    expect(friendlyError(error)).toMatchObject({
      title: "会话队列已满",
      code: "queue_full",
      status: 429,
      requestId: "req_1",
      retryAfter: 15,
    });
  });

  it("FR-UI-APP3 maps approval_expired to a terminal message", () => {
    const error = new ApiError({ status: 410, code: "approval_expired" });
    expect(friendlyError(error).title).toBe("审批已过期");
  });

  it("FR-UI-CONN3 maps network failures", () => {
    expect(friendlyError(new TypeError("Failed to fetch")).code).toBe("network_error");
  });
});
