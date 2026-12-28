import "@mantine/core/styles.css";
import { mount } from "./mount";
import { ReasoningVisual } from "./disclosure_visual";

export function mountReasoning(steps: Parameters<typeof ReasoningVisual>[0]["steps"]): void {
  const width = window.innerWidth - (window.innerWidth <= 560 ? 0 : 240);
  mount(<ReasoningVisual width={width} steps={steps} />);
}
Object.assign(window, { mountReasoning });
