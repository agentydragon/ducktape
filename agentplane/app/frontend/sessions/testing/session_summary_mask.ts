import { clone, create, type MessageInitShape } from "@bufbuild/protobuf";
import { isReflectMessage, reflect, type ReflectMessage } from "@bufbuild/protobuf/reflect";

import { SessionSummarySchema, type SessionSummary } from "../../../../history_service/api/history/history_service_pb";

/** Return a private summary copy with only the requested proto field paths. */
export function maskSessionSummary(
  source: MessageInitShape<typeof SessionSummarySchema>,
  paths: readonly string[]
): SessionSummary {
  const summary = clone(SessionSummarySchema, create(SessionSummarySchema, source));
  if (paths.length) retainFields(reflect(SessionSummarySchema, summary), ["session_id", ...paths]);
  return summary;
}

function retainFields(message: ReflectMessage, paths: readonly string[]): void {
  for (const field of message.fields) {
    if (!message.isSet(field) || paths.includes(field.name)) continue;
    const prefix = field.name + ".";
    const children = paths.filter((path) => path.startsWith(prefix)).map((path) => path.slice(prefix.length));
    const value = message.get(field);
    if (children.length && isReflectMessage(value)) retainFields(value, children);
    else message.clear(field);
  }
}
