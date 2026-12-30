import "../src/app.css";

import { createRoot } from "react-dom/client";

import App from "../src/App";

/** Mounts the app at `path`, relative to the page's origin. */
function mountApp(path: string): void {
  history.replaceState(null, "", path);
  const app = document.getElementById("app");
  if (!app) throw new Error("missing #app");
  createRoot(app).render(<App />);
}

declare global {
  interface Window {
    propsApp: { mountApp: typeof mountApp };
  }
}
window.propsApp = { mountApp };
