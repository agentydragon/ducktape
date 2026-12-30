import type { JSX } from "react";

import { SessionsScreen } from "./sessions-screen";
import { SyncScreen } from "./sync-screen";

type AppProps = { pathname?: string };

export function App({ pathname = window.location.pathname }: AppProps = {}): JSX.Element {
  return pathname === "/sync" ? <SyncScreen /> : <SessionsScreen />;
}
