import { type JSX } from "react";

import type { EventStreamState } from "../event_stream";
import { useLiveNow } from "../live_time";
import type { AllQuotasView } from "./schema";
import { Dashboard } from "./dashboard";

export function App({
  embedded = false,
  stream,
}: {
  embedded?: boolean;
  stream: EventStreamState<AllQuotasView>;
}): JSX.Element {
  const now = useLiveNow();

  const connecting = stream.connection === "connecting";
  const stopped = stream.connection === "offline" || stream.connection === "reconnecting";
  return (
    <Dashboard
      quotas={stream.view}
      now={now}
      error={stream.error}
      connecting={connecting}
      stopped={stopped}
      embedded={embedded}
      health={stream.health}
      connection={stream.connection}
    />
  );
}
