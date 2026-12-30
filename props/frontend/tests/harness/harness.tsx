// The full app, which the navigation tests mount once they have set the address.

import { createRoot } from "react-dom/client";

import "../../src/app.css";
import App from "../../src/App";

const app = document.getElementById("app");
if (!app) throw new Error("missing #app");
const root = createRoot(app);

declare global {
  interface Window {
    mountApp: () => void;
  }
}
window.mountApp = () => root.render(<App />);
