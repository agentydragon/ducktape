// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";

import { sessionViewRecorder } from "./view_recorder";

describe("Agentplane Session view User Timing", () => {
  afterEach(() => {
    delete window.__agentplaneSessionViewMarksEnabled;
    vi.unstubAllGlobals();
  });

  it("uses the browser test harness opt-in and preserves the Agentplane mark prefix", () => {
    const mark = vi.fn();
    vi.stubGlobal("performance", { mark, now: () => 10 });
    sessionViewRecorder.mark({ kind: "load-older" });
    expect(mark).not.toHaveBeenCalled();

    window.__agentplaneSessionViewMarksEnabled = true;
    sessionViewRecorder.mark({ kind: "follow", following: false, reason: "wheel-up" });
    expect(mark).toHaveBeenCalledWith("agentplane:session-view:follow", {
      detail: { kind: "follow", following: false, reason: "wheel-up" },
    });
  });
});
