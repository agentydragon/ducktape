import "@mantine/core/styles.css";
import { mount } from "../../testing/mount";
import { ReasoningVisual } from "./disclosure_visual";
import { shellCallFixtureData, type ShellCallFixtureName } from "../testing/shell_call_data";

export function mountShellCall(steps: (ShellCallFixtureName | "reasoning")[]): void {
  const calls = shellCallFixtureData();
  mount(
    <ReasoningVisual
      steps={steps.map((step) =>
        step === "reasoning" ? "The containers are up, so the holdings query is next." : calls[step]
      )}
    />
  );
}
declare global {
  interface Window {
    mountShellCall: typeof mountShellCall;
  }
}
window.mountShellCall = mountShellCall;
