import "@mantine/core/styles.css";

import { SyncScreen } from "../sync-screen";
import { mount } from "../testing/mount";
import { pairedStatus, unpairedStatus } from "../testing/pages";
import { serve } from "../testing/routes";

function mountSync(credential: "paired" | "unpaired"): void {
  serve(credential === "paired" ? pairedStatus : unpairedStatus);
  mount(<SyncScreen />);
}

declare global {
  interface Window {
    sync: { mountSync: typeof mountSync };
  }
}
window.sync = { mountSync };
