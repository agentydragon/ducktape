import { mountApp, publishFlag } from "../../testing/visual_app";

declare global {
  interface Window {
    connections: { mountApp: typeof mountApp; publishFlag: typeof publishFlag };
  }
}
window.connections = { mountApp, publishFlag };
