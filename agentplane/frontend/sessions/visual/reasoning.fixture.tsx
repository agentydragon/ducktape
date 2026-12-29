import "@mantine/core/styles.css";
import { mount } from "../../testing/mount";
import { ReasoningVisual } from "./disclosure_visual";

export function mountReasoning(steps: Parameters<typeof ReasoningVisual>[0]["steps"]): void {
  mount(<ReasoningVisual steps={steps} />);
}
declare global {
  interface Window {
    mountReasoning: typeof mountReasoning;
  }
}
window.mountReasoning = mountReasoning;
