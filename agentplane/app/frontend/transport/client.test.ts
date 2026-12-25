// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from "vitest";

import { fetchWithLogin, HttpError } from "./client";
import { restoreRouteAfterLogin } from "./operator_login";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it.each([
  { wire: '{"detail":"unavailable"}', body: { detail: "unavailable" } },
  { wire: "gateway unavailable", body: "gateway unavailable" },
  { wire: "null", body: null },
])("preserves an HTTP stream refusal as JSON or text: $wire", async ({ wire, body }) => {
  const response = new Response(wire, { status: 503 });
  await expect(HttpError.fromResponse(response)).resolves.toMatchObject({ status: 503, body });
});

it("on a 401 sends the browser to log in once and never hands the response back to the page", async () => {
  const replace = vi.fn();
  vi.stubGlobal("location", { pathname: "/", hash: "#/mcp-servers", replace });
  const statuses = [401, 401, 403];
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => {
      const status = statuses.shift();
      if (status === undefined) throw new Error("unexpected extra fetch");
      return Response.json({ detail: "no session and no accepted token" }, { status });
    })
  );
  const unauthorized = [
    fetchWithLogin("/upstream/actions/agentplane.action_service.ActionService/ListActionGroups"),
    fetchWithLogin("/upstream/actions/agentplane.action_service.ActionService/WatchActionRequests"),
  ];
  // The same pipeline one request later, minus the redirect: had either 401 been handed back to
  // the page, it would have settled before this does.
  const control = fetchWithLogin("/__test/control");
  await expect(
    Promise.race([
      ...unauthorized.map((request) => request.then(() => "401 reached the page")),
      control.then(() => "control settled"),
    ])
  ).resolves.toBe("control settled");
  expect(replace.mock.calls).toEqual([["/auth/login"]]);
  const afterLogin = { hash: "" };
  restoreRouteAfterLogin(afterLogin);
  expect(afterLogin.hash).toBe("#/mcp-servers");
});
