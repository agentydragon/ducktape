import "@mantine/core/styles.css";
import "../session-viewer.css";

import { Paper } from "@mantine/core";

import { sessionFixtureApi } from "../testing/fixtures/session-data";
import { ArchiveTranscript } from "../transcript";
import { mount, PageFrame } from "./mount";

/** Mounts the records of `sessionId` in the viewer's transcript panel, without its header. */
async function mountTranscript(sessionId: string): Promise<void> {
  const { data } = await sessionFixtureApi.listEvents(sessionId, "latest");
  mount(
    <PageFrame>
      <Paper withBorder radius="sm" p="md" className="session-browser-transcript" style={{ height: "100%" }}>
        <ArchiveTranscript
          scopeId={sessionId}
          records={data}
          earlier={{ available: false, loading: false, load: () => {} }}
          tail={null}
        />
      </Paper>
    </PageFrame>
  );
}

declare global {
  interface Window {
    transcript: { mountTranscript: typeof mountTranscript };
  }
}
window.transcript = { mountTranscript };
