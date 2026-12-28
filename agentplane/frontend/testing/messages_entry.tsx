import "@mantine/core/styles.css";
import { SessionViewPayloadField } from "../../history_service/api/history_service_pb";
import { ItemKind } from "../../proto/event_pb";
import { testEntity, testItem } from "../sessions/testing/entity";
import { reference } from "../sessions/testing/state";
import { HistoryRowVisual } from "./disclosure_visual";
import { registerRoutes } from "./fetch_mock";
import { historyArchive } from "./history_archive";
import { mount } from "./mount";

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
  const width = window.innerWidth - (window.innerWidth <= 560 ? 0 : 240);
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
  mount(<HistoryRowVisual width={width} entities={[message]} bodies={new Map([[`test-entity-1:${field}`, text]])} />);
}

Object.assign(window, { mountMessage });
