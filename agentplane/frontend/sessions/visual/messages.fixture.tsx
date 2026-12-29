import "@mantine/core/styles.css";
import { SessionViewPayloadField } from "../../../history_service/api/history_service_pb";
import { ItemKind } from "../../../proto/event_pb";
import { testEntity, testItem } from "../testing/entity";
import { reference } from "../testing/state";
import { HistoryRowVisual } from "./disclosure_visual";
import { registerRoutes } from "../../testing/fetch_mock";
import { historyArchive } from "../testing/history_archive";
import { mount } from "../../testing/mount";

registerRoutes(...historyArchive().routes);

export function mountMessage({
  author,
  text,
  streaming = true,
}: {
  author: "user" | "assistant";
  text: string;
  streaming?: boolean;
}): void {
  const message =
    author === "user"
      ? testEntity(1, {
          case: "confirmedInput",
          value: {
            harnessMessageId: "test-entity-1",
            inputRef: reference("test-entity-1", SessionViewPayloadField.CONFIRMED_INPUT),
          },
        })
      : testItem(1, ItemKind.ASSISTANT_TEXT, streaming ? { completion: { case: undefined } } : {}, {
          textRef: reference("test-entity-1", SessionViewPayloadField.TEXT),
        });
  const field = author === "user" ? "confirmed_input" : "text";
  mount(<HistoryRowVisual entities={[message]} bodies={new Map([[`test-entity-1:${field}`, text]])} />);
}

declare global {
  interface Window {
    mountMessage: typeof mountMessage;
  }
}
window.mountMessage = mountMessage;
