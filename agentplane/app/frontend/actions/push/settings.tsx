import {
  WebPushService,
  type PushSubscription,
  type PushSubscriptionChunk,
} from "../../../../action_service/api/web_push/web_push_service_pb";
import { Button, Code, Group, Paper, Stack, Switch, Text } from "@mantine/core";
import { type JSX, useCallback, useEffect, useState } from "react";
import { ConnectError } from "@connectrpc/connect";
import { displayableError } from "../../transport/client";
import {
  useWatchCollection,
  type CollectionConfig,
  type CollectionFrame,
  type CollectionWatchHandlers,
} from "../../transport/watch_collection";
import { binaryClient, followConnect } from "../../transport/connect";

import { notificationPreviewsEnabled, setNotificationPreviewsEnabled } from "./preview_preference";

const PUSH_PATH = "/upstream/actions/v1/operator/push";
const pushService = binaryClient(WebPushService, "/upstream/actions");

function keyBytes(value: string): Uint8Array {
  const padded = value.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((value.length + 3) % 4);
  return Uint8Array.from(atob(padded), (char) => char.charCodeAt(0));
}

/** Name the request in the error because this page loads config and subscriptions together. */
async function pushCall<T>(method: string, path: string, call: () => Promise<T>): Promise<T> {
  try {
    return await call();
  } catch (error) {
    if (error instanceof ConnectError)
      throw new Error(`${method} ${new URL(path, window.location.href).pathname}: ${error.message}`, { cause: error });
    throw error;
  }
}

const DEVICES: CollectionConfig<PushSubscription, string> = {
  kind: "Push subscription",
  key: (subscription) => subscription.endpoint,
  removal: { key: (endpoint) => endpoint },
};

function followDevices(
  handlers: CollectionWatchHandlers<CollectionFrame<PushSubscription, PushSubscriptionChunk, string>>
): () => void {
  return followConnect((options) => pushService.watchPushSubscriptions({}, options), {
    ...handlers,
    onFrame: ({ frame }) => {
      handlers.onFrame(frame.case === "removedEndpoint" ? { case: "removed", value: frame.value } : frame);
    },
  });
}

const deviceChunk = (chunk: PushSubscriptionChunk): PushSubscription[] => chunk.pushSubscriptions;

export function PushSettings(): JSX.Element {
  const { items: devices, connection, reset: setDevices } = useWatchCollection(DEVICES, followDevices, deviceChunk);
  const [key, setKey] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(true);
  const [current, setCurrent] = useState<string | null>(null);

  const [showPreviews, setShowPreviews] = useState<boolean | null>(null);
  useEffect(() => {
    void notificationPreviewsEnabled().then(setShowPreviews);
  }, []);

  async function updatePreviews(enabled: boolean): Promise<void> {
    setBusy(true);
    try {
      await setNotificationPreviewsEnabled(enabled);
      setShowPreviews(enabled);
      setError(null);
    } catch (failure) {
      setError(displayableError(failure));
    } finally {
      setBusy(false);
    }
  }

  const refresh = useCallback(async () => {
    setLoading(true);
    try {
      const [config, registered] = await Promise.all([
        pushCall("GET", `${PUSH_PATH}/config`, () => pushService.getPushConfig({})),
        pushCall("GET", `${PUSH_PATH}/subscriptions`, () => pushService.listPushSubscriptions({})),
      ]);
      setKey(config.applicationServerKey ?? null);
      setDevices(registered.pushSubscriptions);
      if ("serviceWorker" in navigator) {
        const registration = await navigator.serviceWorker.getRegistration("/sw.js");
        setCurrent((await registration?.pushManager.getSubscription())?.endpoint ?? null);
      }
      setError(null);
    } catch (failure) {
      setError(displayableError(failure));
    } finally {
      setLoading(false);
    }
  }, [setDevices]);
  useEffect(() => void refresh(), [refresh]);

  async function enable(): Promise<void> {
    setBusy(true);
    try {
      if (!key || !("serviceWorker" in navigator) || !("PushManager" in window))
        throw new Error("Web Push is not configured or supported by this browser.");
      if ((await Notification.requestPermission()) !== "granted")
        throw new Error("Notification permission was not granted.");
      await navigator.serviceWorker.register("/sw.js");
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
      await pushCall("POST", `${PUSH_PATH}/subscriptions`, () =>
        pushService.createPushSubscription({
          endpoint: body.endpoint!,
          p256dh: body.keys!.p256dh!,
          auth: body.keys!.auth!,
        })
      );
      await refresh();
    } catch (failure) {
      setError(displayableError(failure));
    } finally {
      setBusy(false);
    }
  }

  async function forget(endpoint: string): Promise<void> {
    setBusy(true);
    try {
      await pushCall("DELETE", `${PUSH_PATH}/subscriptions?endpoint=${encodeURIComponent(endpoint)}`, () =>
        pushService.deletePushSubscription({ endpoint })
      );
      if (endpoint === current) {
        const registration = await navigator.serviceWorker.getRegistration("/sw.js");
        await (await registration?.pushManager.getSubscription())?.unsubscribe();
        setCurrent(null);
      }
      await refresh();
    } catch (failure) {
      setError(displayableError(failure));
    } finally {
      setBusy(false);
    }
  }

  const thisBrowserRegistered = current !== null && devices?.some((device) => device.endpoint === current) === true;

  const unavailable = loading
    ? "Loading notification settings…"
    : error && !key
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
      {error && <Text c="red">{error}</Text>}
      {unavailable && <Text role="status">{unavailable}</Text>}
      {!thisBrowserRegistered && unavailable === null && (
        <Button onClick={() => void enable()} loading={busy} style={{ alignSelf: "flex-start" }}>
          Register this browser
        </Button>
      )}
      {thisBrowserRegistered && "caches" in window && (
        <Switch
          label="Show Gmail subjects and Tana node names in this browser’s notifications"
          description="These details may be visible on the lock screen."
          checked={showPreviews ?? false}
          disabled={busy || showPreviews === null}
          onChange={(event) => void updatePreviews(event.currentTarget.checked)}
        />
      )}
      {connection.phase === "reconnecting" && (
        <Text role="status" c="dimmed" size="sm">
          Connection lost; showing last registered browsers. Reconnecting…
        </Text>
      )}
      {devices?.map((device) => (
        <Paper withBorder p="sm" key={device.endpoint}>
          <Group justify="space-between">
            <Stack gap={2}>
              <Text size="sm">
                {device.userAgent || "Unknown browser"}
                {device.endpoint === current ? " (this browser)" : ""}
              </Text>
              <Code style={{ maxWidth: 500, overflow: "hidden", textOverflow: "ellipsis" }}>{device.endpoint}</Code>
            </Stack>
            <Button color="red" variant="light" onClick={() => void forget(device.endpoint)} loading={busy}>
              Forget
            </Button>
          </Group>
        </Paper>
      ))}
    </Stack>
  );
}
