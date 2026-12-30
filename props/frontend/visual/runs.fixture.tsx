import "../src/app.css";

import DefinitionDetail from "../src/components/DefinitionDetail";
import RunsBrowser from "../src/components/RunsBrowser";
import { definitionData } from "./fixtures/definition";
import { runs } from "./fixtures/runs";
import { mount } from "./mount";

function mountRunsBrowser(): void {
  mount(<RunsBrowser initialRuns={runs} initialTotalCount={runs.length} />);
}
function mountDefinitionDetail(): void {
  mount(<DefinitionDetail data={definitionData} />);
}

declare global {
  interface Window {
    runs: {
      mountRunsBrowser: typeof mountRunsBrowser;
      mountDefinitionDetail: typeof mountDefinitionDetail;
    };
  }
}
window.runs = { mountRunsBrowser, mountDefinitionDetail };
