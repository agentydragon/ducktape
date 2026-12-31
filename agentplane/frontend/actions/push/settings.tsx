import { WebPushService, type PushSubscription } from "../../../action_service/api/web_push_service_pb";
import { Button, Code, Group, Paper, Stack, Switch, Text } from "@mantine/core";
import { type JSX, useCallback, useEffect, useState } from "react";
import { ConnectError } from "@connectrpc/connect";
import { useMutation } from "@tanstack/react-query";
import { displayableError } from "../../transport/client";
import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../../transport/watch_collection";
import { binaryClient, followConnect } from "../../transport/connect";
import { itemMutation, useMutationProgress } from "../../transport/query";
import { streamRegistry, useStreamStatus } from "../../transport/stream_status";
import { ChangeFailure } from "../../ui/change_failure";
import { LastSeen } from "../../ui/last_seen";
import { PendingMark } from "../../ui/pending_mark";
import { Placeholder, SkeletonOf, SkeletonText } from "../../ui/placeholder";

import { notificationPreviewsEnabled, setNotificationPreviewsEnabled } from "./preview_preference";

const pushService = binaryClient(WebPushService, "/upstream/actions");

function keyBytes(value: string): Uint8Array {
  const padded = value.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((value.length + 3) % 4);
  return Uint8Array.from(atob(padded), (char) => char.charCodeAt(0));
}

/** Name the request in the error because this page loads config and subscriptions together. */
async function pushCall<T>(operation: string, call: () => Promise<T>): Promise<T> {
  try {
    return await call();
  } catch (error) {
    if (error instanceof ConnectError) throw new Error(`${operation}: ${error.message}`, { cause: error });
    throw error;
  }
}

const DEVICES: CollectionConfig<PushSubscription, string> = {
  kind: "Push subscription",
  key: (subscription) => subscription.endpoint,
  removal: { key: (endpoint) => endpoint },
};

function followDevices(handlers: CollectionWatchHandlers<CollectionFrame<PushSubscription, string>>): () => void {
  return followConnect((options) => pushService.watchPushSubscriptions({}, options), {
    ...handlers,
    onFrame: ({ frame }) => {
      handlers.onFrame(frame.case === "removedEndpoint" ? { case: "removed", value: frame.value } : frame);
    },
  });
}

/** A change's failure, beside the control that started it. */
/** Forget for one registered browser, holding and reporting only that browser's change. */
function ForgetButton({
  endpoint,
  forget,
  disabled,
}: {
  endpoint: string;
  forget: (endpoint: string) => Promise<void>;
  /** The list is not current. */
  disabled: boolean;
}): JSX.Element {
  const change = itemMutation("push-subscription", endpoint, "forget", "Forget a registered browser");
  const { mutate } = useMutation({ ...change, mutationFn: () => forget(endpoint) });
  const { pending, error, shownBy } = useMutationProgress(change.mutationKey);
  return (
    <Stack gap={4} align="flex-end">
      <Button ref={shownBy} color="red" variant="light" onClick={() => mutate()} loading={pending} disabled={disabled}>
        Forget
      </Button>
      <ChangeFailure error={error} />
    </Stack>
  );
}

const THIS_BROWSER = "this-browser";

export function PushSettings(): JSX.Element {
  const {
    items: devices,
    connection,
    current: devicesCurrent,
    reset: setDevices,
  } = useWatchCollection(DEVICES, followDevices);
  const devicesStream = useStreamStatus("Registered browsers", connection);
  const [key, setKey] = useState<string | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  /** When the settings read in flight began; null while none is. */
  const [loadingSince, setLoadingSince] = useState<number | null>(() => streamRegistry.now());
  const [current, setCurrent] = useState<string | null>(null);

  const [showPreviews, setShowPreviews] = useState<boolean | null>(null);
  useEffect(() => {
    void notificationPreviewsEnabled().then(setShowPreviews);
  }, []);

  const previewsChange = itemMutation("notification-previews", THIS_BROWSER, "set", "Change notification previews");
  const updatePreviews = useMutation({
    ...previewsChange,
    mutationFn: (enabled: boolean) => setNotificationPreviewsEnabled(enabled),
    onSuccess: (_, enabled) => setShowPreviews(enabled),
  });
  const previews = useMutationProgress(previewsChange.mutationKey);

  const refresh = useCallback(async () => {
    setLoadingSince(streamRegistry.now());
    try {
      const [config, registered] = await Promise.all([
        pushCall("Could not load notification configuration", () => pushService.getPushConfig({})),
        pushCall("Could not load registered browsers", () => pushService.listPushSubscriptions({})),
      ]);
      setKey(config.applicationServerKey ?? null);
      setDevices(registered.pushSubscriptions);
      if ("serviceWorker" in navigator) {
        const registration = await navigator.serviceWorker.getRegistration("/sw.js");
        setCurrent((await registration?.pushManager.getSubscription())?.endpoint ?? null);
      }
      setLoadError(null);
    } catch (failure) {
      setLoadError(displayableError(failure));
    } finally {
      setLoadingSince(null);
    }
  }, [setDevices]);
  useEffect(() => void refresh(), [refresh]);

  async function register(): Promise<void> {
    if (!key || !("serviceWorker" in navigator) || !("PushManager" in window))
      throw new Error("Web Push is not configured or supported by this browser.");
    if ((await Notification.requestPermission()) !== "granted")
      throw new Error("Notification permission was not granted.");
    await navigator.serviceWorker.register("/sw.js", { updateViaCache: "none" });
    const registration = await navigator.serviceWorker.ready;
    let subscription = await registration.pushManager.getSubscription();
    if (subscription) {
      const oldKey = subscription.options.applicationServerKey;
      const expected = keyBytes(key);
      if (
        !oldKey ||
        oldKey.byteLength !== expected.length ||
        !new Uint8Array(oldKey).every((byte, i) => byte === expected[i])
      ) {
        await subscription.unsubscribe();
        subscription = null;
      }
    }
    subscription ??= await registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
    const body = subscription.toJSON();
    if (!body.endpoint || !body.keys?.p256dh || !body.keys.auth)
      throw new Error("Browser returned an incomplete push subscription.");
    await pushCall("Could not register this browser", () =>
      pushService.createPushSubscription({
        endpoint: body.endpoint!,
        p256dh: body.keys!.p256dh!,
        auth: body.keys!.auth!,
      })
    );
    await refresh();
  }

  async function forget(endpoint: string): Promise<void> {
    await pushCall("Could not forget this browser", () => pushService.deletePushSubscription({ endpoint }));
    if (endpoint === current) {
      const registration = await navigator.serviceWorker.getRegistration("/sw.js");
      await (await registration?.pushManager.getSubscription())?.unsubscribe();
      setCurrent(null);
    }
    await refresh();
  }

  const registerChange = itemMutation(
    "push-subscription",
    THIS_BROWSER,
    "register",
    "Register this browser for notifications"
  );
  const registerBrowser = useMutation({ ...registerChange, mutationFn: register });
  const registering = useMutationProgress(registerChange.mutationKey);

  const thisBrowserRegistered = current !== null && devices?.some((device) => device.endpoint === current) === true;

  // Until the first read answers, nothing is known of this server's Web Push; a read again keeps what is shown.
  const waitingSince = key === null && loadError === null ? loadingSince : null;
  const unavailable =
    waitingSince !== null
      ? null
      : loadError && !key
        ? "Could not load notification settings. Retry to check whether registration is available."
        : !key
          ? "Browser notifications are not configured on this server (no Web Push application server key)."
          : !window.isSecureContext
            ? "Browser notifications require a secure HTTPS connection."
            : !("serviceWorker" in navigator) || !("PushManager" in window) || !("Notification" in window)
              ? "This browser does not support Web Push notifications."
              : Notification.permission === "denied"
                ? "Notifications are blocked for this site. Allow them in your browser settings, then retry."
                : null;

  return (
    <Stack>
      <Text c="dimmed">
        Register this browser for Action approval notifications and manage the operator&apos;s registered browsers.
      </Text>
      {loadError && <Text c="red">{loadError}</Text>}
      {waitingSince !== null && (
        <Placeholder waitingFor="notification settings" since={waitingSince} shape="lines" count={2} />
      )}
      {unavailable && <Text role="status">{unavailable}</Text>}
      {waitingSince === null && !thisBrowserRegistered && unavailable === null && (
        <Stack gap={4} align="flex-start">
          <Button ref={registering.shownBy} onClick={() => registerBrowser.mutate()} loading={registering.pending}>
            Register this browser
          </Button>
          <ChangeFailure error={registering.error} />
        </Stack>
      )}
      {thisBrowserRegistered && "caches" in window && (
        <Stack gap={4}>
          <Switch
            ref={previews.shownBy}
            label={
              <Group gap={6} wrap="nowrap" component="span">
                Show Gmail subjects and Tana node names in this browser’s notifications
                <PendingMark mutationKey={previewsChange.mutationKey} />
              </Group>
            }
            description="These details may be visible on the lock screen."
            checked={showPreviews ?? false}
            disabled={previews.pending || showPreviews === null}
            onChange={(event) => updatePreviews.mutate(event.currentTarget.checked)}
          />
          <ChangeFailure error={previews.error} />
        </Stack>
      )}
      {devices === null ? (
        waitingSince === null && (
          <Placeholder
            waitingFor={devicesStream.name}
            since={devicesStream.connection.since}
            shape="items"
            count={1}
            item={(width) => (
              <Paper withBorder p="sm">
                <Group justify="space-between" wrap="nowrap">
                  <Stack gap={2} flex={1}>
                    <SkeletonText width={width} />
                    <SkeletonOf width="80%">
                      {/* A line of code: empty, the Code would be only its padding. */}
                      <Code>{"\u00a0"}</Code>
                    </SkeletonOf>
                  </Stack>
                  <SkeletonOf width="5rem">
                    <Button variant="light" />
                  </SkeletonOf>
                </Group>
              </Paper>
            )}
          />
        )
      ) : (
        <LastSeen status={devicesStream}>
          <Stack>
            {devices.map((device) => (
              <Paper withBorder p="sm" key={device.endpoint}>
                <Group justify="space-between">
                  <Stack gap={2}>
                    <Text size="sm">
                      {device.userAgent || "Unknown browser"}
                      {device.endpoint === current ? " (this browser)" : ""}
                    </Text>
                    <Code style={{ maxWidth: 500, overflow: "hidden", textOverflow: "ellipsis" }}>
                      {device.endpoint}
                    </Code>
                  </Stack>
                  <ForgetButton endpoint={device.endpoint} forget={forget} disabled={!devicesCurrent} />
                </Group>
              </Paper>
            ))}
          </Stack>
        </LastSeen>
      )}
    </Stack>
  );
}
