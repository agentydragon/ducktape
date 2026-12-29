import { VolumePurpose } from "../../proto/volume_pb";

export function purposeName(purpose: VolumePurpose): string {
  switch (purpose) {
    case VolumePurpose.WORKSPACE:
      return "Workspace";
    case VolumePurpose.HARNESS_STORE:
      return "Harness store";
    default:
      return "Unknown";
  }
}
