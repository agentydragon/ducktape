import "@mantine/core/styles.css";
import "../session-viewer.css";

import { MachineImportProgressPage } from "../import-progress";
import { sessionFixtureApi } from "../testing/fixtures/session-data";
import { mount, PageFrame } from "./mount";

function mountImportProgress(): void {
  mount(
    <PageFrame>
      <MachineImportProgressPage api={sessionFixtureApi} />
    </PageFrame>
  );
}

declare global {
  interface Window {
    importProgress: { mountImportProgress: typeof mountImportProgress };
  }
}
window.importProgress = { mountImportProgress };
