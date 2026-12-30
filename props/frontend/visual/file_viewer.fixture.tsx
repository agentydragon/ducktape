import "../src/app.css";

import FileViewer from "../src/components/FileViewer";
import { critiqueIssues, fileContent, fps, gradingEdges, tps } from "./fixtures/files";
import { mount } from "./mount";

function mountAnnotated(): void {
  mount(
    <FileViewer
      file={fileContent}
      tps={tps}
      fps={fps}
      critiqueIssues={critiqueIssues}
      gradingEdges={gradingEdges}
      snapshotSlug="test-snapshot"
    />
  );
}
function mountGroundTruth(): void {
  mount(<FileViewer file={fileContent} tps={tps} fps={fps} snapshotSlug="test-snapshot" />);
}

declare global {
  interface Window {
    fileViewer: {
      mountAnnotated: typeof mountAnnotated;
      mountGroundTruth: typeof mountGroundTruth;
    };
  }
}
window.fileViewer = { mountAnnotated, mountGroundTruth };
