import "@mantine/core/styles.css";

import { Route, Routes, useParams } from "react-router";
import type { JSX } from "react";

import { ConnectionService } from "../../../mcp_edge/api/connection_service_pb";
import { identityRoutes } from "../../identities/testing/identity_routes";
import { registerRoutes } from "../../testing/fetch_mock";
import { publishStreams } from "../../testing/network";
import { mountPage, mountSettingsTab } from "../../testing/page_frame";
import { ConnectionConsent } from "../consent";
import { Connections } from "../management";
import { connectionRoutes, credentialRoutes } from "../testing/connection_fixtures";

registerRoutes(...connectionRoutes, ...credentialRoutes, ...identityRoutes);

function mountSettings(): void {
  mountSettingsTab(<Connections />);
}

function ConsentScreen(): JSX.Element {
  return <ConnectionConsent handle={useParams().handle!} />;
}

function mountConsent(handle: string): void {
  mountPage(
    `/connection-enrollments/${handle}`,
    <Routes>
      <Route path="/connection-enrollments/:handle" element={<ConsentScreen />} />
    </Routes>
  );
}

function renameConnection(): void {
  publishStreams(ConnectionService.method.watchConnections);
}

declare global {
  interface Window {
    connections: {
      mountSettings: typeof mountSettings;
      mountConsent: typeof mountConsent;
      renameConnection: typeof renameConnection;
    };
  }
}
window.connections = { mountSettings, mountConsent, renameConnection };
