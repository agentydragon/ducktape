import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";

import { Dashboard } from "./dashboard";
import { restoreDashboardReturnTarget } from "./event_stream";

restoreDashboardReturnTarget();
createRoot(document.getElementById("root")!).render(
  <BrowserRouter>
    <Dashboard />
  </BrowserRouter>
);
