import { type Timestamp } from "@bufbuild/protobuf/wkt";
import { timestampText } from "../transport/response_fields";

/** ISO text used by time labels, derived from the generated timestamp at the UI boundary. */
export function timestampLabel(value: Timestamp | undefined): string | null {
  if (!value) return null;
  try {
    return timestampText(value) ?? null;
  } catch {
    return null;
  }
}
