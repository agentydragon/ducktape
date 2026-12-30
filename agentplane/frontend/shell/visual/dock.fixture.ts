import { mountApp } from "../../testing/visual_app";

declare global {
  interface Window {
    dockVisual: { mountApp: typeof mountApp };
  }
}
window.dockVisual = { mountApp };
