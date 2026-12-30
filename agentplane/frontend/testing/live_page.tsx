/** A page that reads the live Session and Environment inventories, with the mock services behind them. */
import type { JSX, ReactNode } from "react";

import { EnvironmentsLiveProvider } from "../environments/live";
import { environmentRoutes } from "../environments/testing/environment_routes";
import { identityRoutes } from "../identities/testing/identity_routes";
import { notificationRoutes } from "../notifications/testing/notification_fixtures";
import { ReferenceDirectoryProvider } from "../references/directory";
import { RoutedSessionsLiveProvider } from "../sessions/live";
import { sessionRoutes } from "../sessions/testing/session_routes";
import type { Route } from "./fetch_mock";
import { frontendConfigRoutes } from "./frontend_config_routes";

export const liveRoutes: Route[] = [
  ...frontendConfigRoutes,
  ...sessionRoutes,
  ...environmentRoutes,
  ...identityRoutes,
  ...notificationRoutes,
];

export function LiveProviders({ children }: { children: ReactNode }): JSX.Element {
  return (
    <RoutedSessionsLiveProvider>
      <EnvironmentsLiveProvider>
        <ReferenceDirectoryProvider>{children}</ReferenceDirectoryProvider>
      </EnvironmentsLiveProvider>
    </RoutedSessionsLiveProvider>
  );
}
