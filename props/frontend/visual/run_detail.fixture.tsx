import "../src/app.css";

import RunDetail from "../src/components/RunDetail";
import { fileContent } from "./fixtures/files";
import { llmRequests } from "./fixtures/llm_requests";
import { criticRunDetail } from "./fixtures/runs";
import { snapshotDetail } from "./fixtures/snapshot";
import { mount } from "./mount";

function mountCriticRun(): void {
  mount(
    <RunDetail
      runId={criticRunDetail.agent_run_id}
      initialRun={criticRunDetail}
      initialSnapshotDetail={snapshotDetail}
      initialFileContents={new Map([[fileContent.path, fileContent]])}
      initialLLMRequests={llmRequests}
    />
  );
}

declare global {
  interface Window {
    runDetail: {
      mountCriticRun: typeof mountCriticRun;
    };
  }
}
window.runDetail = { mountCriticRun };
