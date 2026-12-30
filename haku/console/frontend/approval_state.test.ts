import { describe, expect, it } from "vitest";

import { capabilityRequestItems, geolocationApprovalQueueId, screenshotApprovalQueueId } from "./approval_state";

describe("capability request state", () => {
  it("orders mixed geolocation and screenshot requests newest first", () => {
    const items = capabilityRequestItems(
      [{ id: "geo_old", mode: "geolocation", createdAt: "2026-07-07T10:00:00Z" }],
      [{ id: "shot_new", createdAt: "2026-07-12T10:01:00Z" }]
    );

    expect(items.map((item) => item.id)).toEqual([
      screenshotApprovalQueueId("shot_new"),
      geolocationApprovalQueueId("geo_old"),
    ]);
  });
});
