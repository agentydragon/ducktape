import "@mantine/core/styles.css";
import "../session-viewer.css";

import { App } from "../app";
import { longRelatedSessionFixtureApi } from "../testing/fixtures/session-data";
import { mount } from "./mount";

function mountViewer(path: string): void {
  mount(<App api={longRelatedSessionFixtureApi} />, path);
}

declare global {
  interface Window {
    sessionViewer: { mountViewer: typeof mountViewer };
  }
}
window.sessionViewer = { mountViewer };
