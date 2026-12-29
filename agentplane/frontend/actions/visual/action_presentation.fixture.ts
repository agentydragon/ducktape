import { mountSession, showActionPreview } from "../../testing/visual_app";

declare global {
  interface Window {
    presentation: { mountSession: typeof mountSession; showActionPreview: typeof showActionPreview };
  }
}
window.presentation = { mountSession, showActionPreview };
