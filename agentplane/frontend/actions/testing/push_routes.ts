/** Mock browser push registrations. */
import { WebPushService } from "../../../action_service/api/web_push_service_pb";
import { timestampAgo } from "../../testing/clock";
import { rpcRoute, type Route } from "../../testing/fetch_mock";
import { liveRpcWatch, publishStreams } from "../../testing/network";

let otherBrowserAdded = false;

export function addPushBrowser(): void {
  otherBrowserAdded = true;
  publishStreams(WebPushService.method.watchPushSubscriptions);
}

const caughtUp = { frame: { case: "caughtUp", value: {} } } as const;

export const pushRoutes: Route[] = [
  rpcRoute(WebPushService.method.getPushConfig, () => ({})),
  rpcRoute(WebPushService.method.listPushSubscriptions, () => ({ pushSubscriptions: [] })),
  rpcRoute(WebPushService.method.watchPushSubscriptions, (_input, signal) =>
    liveRpcWatch(
      WebPushService.method.watchPushSubscriptions,
      [caughtUp],
      () =>
        otherBrowserAdded
          ? [
              {
                frame: {
                  case: "upsert" as const,
                  value: {
                    endpoint: "https://push.example/browser",
                    userAgent: "Second browser",
                    createdAt: timestampAgo(0),
                  },
                },
              },
            ]
          : [],
      signal
    )
  ),
];
