import { mountApp } from "../../testing/visual_app";

declare global {
  interface Window {
    bindings: { mountApp: typeof mountApp };
  }
}
window.bindings = { mountApp };
