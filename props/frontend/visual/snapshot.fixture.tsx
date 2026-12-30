import "../src/app.css";

import SnapshotDetailPage from "../src/pages/SnapshotDetailPage";
import { fileTree, snapshotClusters, snapshotDetail } from "./fixtures/snapshot";
import { mount } from "./mount";

function mountSnapshot(): void {
  mount(<SnapshotDetailPage slug={snapshotDetail.slug} initialSnapshot={snapshotDetail} initialTree={fileTree} />);
}
function mountClusters(): void {
  mount(
    <SnapshotDetailPage
      slug={snapshotDetail.slug}
      initialSnapshot={snapshotDetail}
      initialTree={fileTree}
      initialClusters={snapshotClusters}
    />
  );
}

declare global {
  interface Window {
    snapshot: {
      mountSnapshot: typeof mountSnapshot;
      mountClusters: typeof mountClusters;
    };
  }
}
window.snapshot = { mountSnapshot, mountClusters };
