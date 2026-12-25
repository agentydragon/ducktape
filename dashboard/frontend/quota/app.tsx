import { useEffect, useState, type JSX } from "react";

import type { EventStreamState } from "../event_stream";
import type { AllQuotasView } from "./schema";
import { Dashboard } from "./dashboard";

const TICK_MS = 1_000;

export function App({
  embedded = false,
  stream,
}: {
  embedded?: boolean;
  stream: EventStreamState<AllQuotasView>;
}): JSX.Element {
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    const tick = globalThis.setInterval(() => setNow(Date.now()), TICK_MS);
    return () => globalThis.clearInterval(tick);
  }, []);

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
