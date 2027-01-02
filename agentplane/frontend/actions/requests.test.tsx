// @vitest-environment happy-dom

import { act } from "react";
import { describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ConnectError, Code } from "@connectrpc/connect";

import {
  ActionService,
  ActionIdentitySchema,
  type ActionRequest,
  ActionRequestSchema,
  ActionState,
  WatchActionRequestsResponseSchema,
  Verdict,
} from "../../action_service/api/action_service_pb";
import { OperatorActionService } from "../../action_service/api/operator_action_service_pb";
import { IdentitySchema } from "../../proto/identity_pb";
import { DEGRADED_AFTER_MS, streamRegistry } from "../transport/stream_status";
import { timestampText } from "../transport/response_fields";
import { actionCaller } from "./presentation";
import { summarizeActionRequests } from "./client";
import { ActionRequests, stateLabel } from "./requests";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import {
  requestWatch,
  button,
  installActionRpc,
  request,
  sendActionRequests,
  sshExec,
  unmountLast,
} from "./testing/harness";
import { mount, renderLive } from "./testing/registry_harness";

describe("ActionRequests", () => {
  it("shows a refused decision's structured error", async () => {
    const failure = { detail: { code: "operator_federation_exchange_failed" } };
    installActionRpc([
      rpcRoute(OperatorActionService.method.decideActionRequest, () => {
        throw new ConnectError(JSON.stringify(failure), Code.Unavailable);
      }),
    ]);
    const container = await renderLive(<ActionRequests />, [request(ActionState.DECISION_PENDING, 1)]);
    await act(async () => button(container, "Approve").click());
    await vi.waitFor(() => expect(container.textContent).toContain(JSON.stringify(failure)));
    expect(container.textContent).not.toContain("[object Object]");
  });

  it("summarizes who asked and when, and folds the full caller and request id behind it", async () => {
    const row = request(ActionState.DECISION_PENDING, 1);
    const container = await renderLive(<ActionRequests />, [row]);
    const caller = actionCaller(row);
    if (caller.kind !== "service-account") throw new Error("Expected the fixture's ServiceAccount caller.");
    const control = button(container, caller.account.name);
    expect(control.getAttribute("aria-expanded")).toBe("false");
    const requested = control.querySelector("time");
    if (!requested) throw new Error("missing the request time in the audit summary");
    expect(Date.parse(requested.dateTime)).toBe(Date.parse(timestampText(row.createdAt) ?? ""));
    expect(container.textContent).toContain(`Requested by ${caller.account.namespace}/${caller.account.name}`);
    expect(container.textContent).toContain(row.id);
    expect(button(container, "Approve").disabled).toBe(false);
  });

  it("renders an Identity caller's name without duplicating its UID", async () => {
    const identity = { name: "fake-workload", uid: "fake-workload-uid" };
    const row = {
      ...request(ActionState.DECISION_PENDING, 2),
      caller: undefined,
      callerIdentity: create(IdentitySchema, identity),
    };
    const container = await renderLive(<ActionRequests />, [row]);

    expect(container.textContent).toContain("Pending (1)");
    const audit = button(container, identity.name);
    expect(audit.getAttribute("aria-expanded")).toBe("false");
    expect(button(container, "Approve").disabled).toBe(false);
    expect(button(container, "Deny").disabled).toBe(false);
    await act(async () => audit.click());
    expect(container.textContent).toContain(`Requested by Identity ${identity.name}`);
    expect(container.textContent).not.toContain(`agentplane-test/${identity.name}`);
    expect(container.textContent).not.toContain(identity.uid);
  });

  it("keeps the ServiceAccount namespace and includes its known caller UID in expanded audit details", async () => {
    const row = request(ActionState.DECISION_PENDING, 6);
    row.callerUid = "fake-service-account-uid";
    const container = await renderLive(<ActionRequests />, [row]);

    await act(async () => button(container, "test-agent").click());
    expect(container.textContent).toContain("Requested by agentplane-test/test-agent · UID fake-service-account-uid");
  });

  it("keeps a request with an unrecognized future caller visible", async () => {
    const row = { ...request(ActionState.DECISION_PENDING, 3), caller: undefined };
    const container = await renderLive(<ActionRequests />, [row]);

    expect(container.textContent).toContain("Pending (1)");
    expect(container.textContent).toContain("Unknown caller");
    expect(button(container, "Approve").disabled).toBe(false);
    expect(button(container, "Deny").disabled).toBe(false);
  });

  it.each([
    ["name", "", "fake-identity-uid"],
    ["UID", "fake-identity", ""],
  ])("rejects an Identity caller without a %s", async (field, name, uid) => {
    const row = request(ActionState.DECISION_PENDING, 4);
    row.caller = undefined;
    row.callerIdentity = create(IdentitySchema, { name, uid });
    await expect(
      summarizeActionRequests(
        ActionState.DECISION_PENDING,
        1,
        rpcFetch([rpcRoute(ActionService.method.queryActionRequests, () => ({ actionRequests: [row] }))])
      )
    ).rejects.toThrow(`The Action Service returned an Identity caller without a ${field}.`);
  });

  it("counts all pages while retaining only the requested prefix", async () => {
    const rows = [request(ActionState.DECISION_PENDING, 1), request(ActionState.DECISION_PENDING, 2)];
    const pages = [{ actionRequests: [rows[0]], nextCursor: "fake-cursor" }, { actionRequests: [rows[1]] }];
    const cursors: Array<string | null> = [];
    const listed = await summarizeActionRequests(
      ActionState.DECISION_PENDING,
      1,
      rpcFetch([
        rpcRoute(ActionService.method.queryActionRequests, (request) => {
          cursors.push(request.page.case === "cursor" ? request.page.value : null);
          return pages[cursors.length - 1];
        }),
      ])
    );
    expect(listed.count).toBe(2);
    expect(listed.requests.map((row) => row.id)).toEqual([rows[0].id]);
    expect(cursors).toEqual([null, "fake-cursor"]);
  });

  it("rejects an ActionRequest that has both known caller kinds", async () => {
    const row = request(ActionState.DECISION_PENDING, 5);
    row.callerIdentity = create(IdentitySchema, { name: "fake-identity", uid: "fake-identity-uid" });
    await expect(
      summarizeActionRequests(
        ActionState.DECISION_PENDING,
        1,
        rpcFetch([rpcRoute(ActionService.method.queryActionRequests, () => ({ actionRequests: [row] }))])
      )
    ).rejects.toThrow("The Action Service returned an ActionRequest with multiple callers.");
  });

  it("renders every pending request with its arguments", async () => {
    const container = await renderLive(<ActionRequests />, [request(ActionState.DECISION_PENDING, 1)]);
    expect(container.textContent).not.toContain(stateLabel(ActionState.DECISION_PENDING));
    expect(button(container, "Approve").getAttribute("aria-label")).toBe("Approve");
    expect(button(container, "Deny").getAttribute("aria-label")).toBe("Deny");
    expect(button(container, "Approve").querySelector("svg")).not.toBeNull();
    expect(button(container, "Deny").querySelector("svg")).not.toBeNull();
    expect(container.textContent).toContain("Exact arguments");
    expect(container.textContent).toContain("test-exact-token");
    expect(container.textContent).toContain("test-exact-password");
  });

  it("draws a registered Action's arguments with its widget, and the card's Raw switch turns them to JSON", async () => {
    const container = await renderLive(<ActionRequests />, [sshExec(ActionState.DECISION_PENDING)]);
    expect(container.textContent).toContain("test-user@test-host.example");
    expect(container.querySelector(".agentplane-command-call")).not.toBeNull();
    expect(container.textContent).not.toContain('"command"');
    const raw = container.querySelector<HTMLInputElement>('input[type="checkbox"]');
    if (!raw) throw new Error("missing the Raw switch");
    await act(async () => raw.click());
    expect(container.textContent).toContain('"command": "echo test-output"');
    expect(container.querySelector(".agentplane-command-call")).toBeNull();
  });

  it("uses a human-facing Action label instead of the technical group and name", async () => {
    const row = {
      ...request(ActionState.DECISION_PENDING, 1),
      action: create(ActionIdentitySchema, { group: "kubernetes_admin", name: "pods_list_in_namespace" }),
      arguments: { namespace: "tofu-controller" },
    };
    const container = await renderLive(<ActionRequests />, [row]);

    expect(container.textContent).toContain("List pods in namespace tofu-controller");
    expect(container.textContent).not.toContain("kubernetes_admin / pods_list_in_namespace");
  });

  it("offers no Raw switch where the arguments show only as their JSON", async () => {
    // An unregistered Action has no pretty argument view for Raw to switch back from.
    const container = await renderLive(<ActionRequests />, [request(ActionState.DECISION_PENDING, 1)]);
    expect(container.querySelector('input[type="checkbox"]')).toBeNull();
    expect(container.textContent).toContain('"token": "test-exact-token"');
  });

  it("renders the caller's own title and description verbatim, as plain text", async () => {
    const row = {
      ...request(ActionState.DECISION_PENDING, 1),
      title: "delete the <b>crashlooping</b> test pod",
      description: "Restarted 14 times in *5* minutes; the rest of the test deployment is healthy.",
    };
    const container = await renderLive(<ActionRequests />, [row]);
    expect(container.textContent).toContain(row.title);
    expect(container.textContent).toContain(row.description);
    expect(container.innerHTML).not.toContain("<b>");
    expect(container.querySelector("em")).toBeNull();
  });

  it("renders a request whose caller supplied no description", async () => {
    const row = { ...request(ActionState.DECISION_PENDING, 1), description: undefined };
    const container = await renderLive(<ActionRequests />, [row]);
    expect(container.textContent).toContain(row.title);
    expect(container.textContent).not.toContain("null");
  });

  it.each([
    ["Approve", "allow", ActionState.ALLOWED],
    ["Deny", "deny", ActionState.DENIED],
  ] as const)("sends a human %s decision and replaces the pending receipt", async (label, verdict, state) => {
    const pending = request(ActionState.DECISION_PENDING, 1);
    const decisions: unknown[] = [];
    installActionRpc([
      rpcRoute(OperatorActionService.method.decideActionRequest, (input) => {
        decisions.push(input);
        return { actionRequest: { ...pending, state, version: 2n } };
      }),
    ]);
    const container = await renderLive(<ActionRequests />, [pending]);

    await act(async () => button(container, label).click());

    expect(decisions).toEqual([
      expect.objectContaining({
        requestId: pending.id,
        verdict: verdict === "allow" ? Verdict.ALLOW : Verdict.DENY,
        expectedVersion: 1n,
      }),
    ]);
    expect(container.textContent).toContain("Pending (0)");
  });

  it("shows each request's own decision progress and failure while others are decided", async () => {
    const first = request(ActionState.DECISION_PENDING, 1);
    const second = request(ActionState.DECISION_PENDING, 2);
    const answer = new Map<string, () => void>();
    installActionRpc([
      rpcRoute(OperatorActionService.method.decideActionRequest, async (input) => {
        await new Promise<void>((resolve) => answer.set(input.requestId, resolve));
        if (input.requestId === first.id) throw new ConnectError("test decision refused", Code.FailedPrecondition);
        return { actionRequest: { ...second, state: ActionState.ALLOWED, version: 2n } };
      }),
    ]);
    const container = await renderLive(<ActionRequests />, [first, second]);
    const card = (row: ActionRequest): HTMLElement => {
      const found = [...container.querySelectorAll<HTMLElement>(".mantine-Paper-root")].find((candidate) =>
        candidate.textContent?.includes(row.id)
      );
      if (found === undefined) throw new Error(`missing the card for ${row.id}`);
      return found;
    };
    const deciding = (row: ActionRequest): boolean => button(card(row), "Approve").dataset.loading === "true";

    await act(async () => button(card(first), "Approve").click());
    await act(async () => button(card(second), "Approve").click());
    await vi.waitFor(() => expect([deciding(first), deciding(second)]).toEqual([true, true]));
    expect([...answer.keys()]).toEqual([first.id, second.id]);

    await act(async () => answer.get(first.id)?.());
    await vi.waitFor(() =>
      expect(card(first).querySelector('[role="alert"]')?.textContent).toContain("test decision refused")
    );
    expect([deciding(first), deciding(second)]).toEqual([false, true]);
    expect(card(second).querySelector('[role="alert"]')).toBeNull();

    await act(async () => answer.get(second.id)?.());
    await vi.waitFor(() => expect(container.textContent).toContain("Pending (1)"));
    expect(card(first).querySelector('[role="alert"]')?.textContent).toContain("test decision refused");
  });

  it("signals the worker only after the pending watch confirms the last decision", async () => {
    const postMessage = vi.fn();
    const previous = Object.getOwnPropertyDescriptor(navigator, "serviceWorker");
    Object.defineProperty(navigator, "serviceWorker", { configurable: true, value: { controller: { postMessage } } });
    try {
      await mount(<ActionRequests />);
      expect(postMessage).not.toHaveBeenCalled();
      await sendActionRequests([request(ActionState.DECISION_PENDING, 1), request(ActionState.DECISION_PENDING, 2)]);
      for (const id of [1, 2]) {
        expect(postMessage).not.toHaveBeenCalled();
        await act(async () =>
          requestWatch.current!.send(
            create(WatchActionRequestsResponseSchema, {
              frame: { case: "upsert", value: request(ActionState.DENIED, id) },
            })
          )
        );
      }
      expect(postMessage).toHaveBeenCalledWith("agentplane-actions-empty");
    } finally {
      if (previous) Object.defineProperty(navigator, "serviceWorker", previous);
      else Reflect.deleteProperty(navigator, "serviceWorker");
    }
  });

  it("renders server-pushed pending state without requests of its own and closes the stream", async () => {
    const container = await mount(<ActionRequests />);
    expect(container.querySelector('[aria-label="Waiting for Actions"]')).not.toBeNull();
    expect(container.textContent).not.toContain("No requests are waiting");
    expect(container.textContent).not.toContain("Pending (0)");
    await sendActionRequests([]);
    expect(container.textContent).toContain("No requests are waiting");
    expect(container.querySelector('[aria-label="Waiting for Actions"]')).toBeNull();
    await sendActionRequests([request(ActionState.DECISION_PENDING, 1)]);
    expect(container.textContent).toContain("Pending (1)");
    // A decision reaches the open stream as an upsert of the request's new state.
    await act(async () =>
      requestWatch.current!.send(
        create(WatchActionRequestsResponseSchema, {
          frame: { case: "upsert", value: request(ActionState.DENIED, 1) },
        })
      )
    );
    expect(container.textContent).toContain("Pending (0)");
    const stream = requestWatch.current;
    expect(stream?.signal.aborted).toBe(false);
    await unmountLast();
    expect(stream?.signal?.aborted).toBe(true);
  });

  it("keeps the last request list through a reconnect's replay until its caughtUp", async () => {
    const kept = request(ActionState.DECISION_PENDING, 1);
    const added = create(ActionRequestSchema, {
      ...request(ActionState.DECISION_PENDING, 2),
      title: "test added request",
    });
    const container = await renderLive(<ActionRequests />, [kept]);
    const replay = await requestWatch.reopen();
    await act(async () => {
      replay.send(create(WatchActionRequestsResponseSchema, { frame: { case: "upsert", value: added } }));
    });
    expect(container.textContent).toContain(kept.title);
    expect(container.textContent).not.toContain(added.title);
    await act(async () => {
      replay.send(create(WatchActionRequestsResponseSchema, { frame: { case: "caughtUp", value: {} } }));
    });
    expect(container.textContent).toContain("Pending (1)");
    expect(container.textContent).toContain(added.title);
    expect(container.textContent).not.toContain(kept.title);
  });

  it("keeps a dropped stream's requests, under Last seen once the topbar's grace has passed", async () => {
    vi.useFakeTimers();
    try {
      const container = await renderLive(<ActionRequests />, [request(ActionState.DECISION_PENDING, 1)]);
      await act(async () => {
        // A dropped fetch stream is retried with a fresh request after backoff.
        requestWatch.current!.drop();
      });
      expect([...streamRegistry.getStatuses().values()].map((status) => status.standing)).toEqual(["current"]);
      expect(container.textContent).toContain("Pending (1)");
      expect(container.textContent).not.toContain("Last seen");

      await act(async () => vi.advanceTimersByTime(DEGRADED_AFTER_MS));
      expect(container.textContent).toContain("Pending (1)");
      expect(container.textContent).toContain("Last seen");
    } finally {
      vi.useRealTimers();
    }
  });
});
