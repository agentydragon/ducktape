import "../src/app.css";

import LLMRequestViewer from "../src/components/LLMRequestViewer";
import { llmAnthropicRequests, llmChatRequests, llmRequests } from "./fixtures/llm_requests";
import { mount } from "./mount";

function mountResponses(): void {
  mount(<LLMRequestViewer requests={llmRequests} initialExpanded={[1]} />);
}
function mountToolCall(): void {
  mount(<LLMRequestViewer requests={llmRequests} initialExpanded={[2]} />);
}
function mountChatCompletions(): void {
  mount(<LLMRequestViewer requests={llmChatRequests} initialExpanded={[4, 5]} />);
}
function mountAnthropic(): void {
  mount(<LLMRequestViewer requests={llmAnthropicRequests} initialExpanded={[6]} />);
}

declare global {
  interface Window {
    llmRequests: {
      mountResponses: typeof mountResponses;
      mountToolCall: typeof mountToolCall;
      mountChatCompletions: typeof mountChatCompletions;
      mountAnthropic: typeof mountAnthropic;
    };
  }
}
window.llmRequests = { mountResponses, mountToolCall, mountChatCompletions, mountAnthropic };
