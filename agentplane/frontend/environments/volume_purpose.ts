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

/** What a volume of this purpose is called inside a sentence, as in "Delete the workspace volume of review-box". */
export function volumeNoun(purpose: VolumePurpose): string {
  switch (purpose) {
    case VolumePurpose.WORKSPACE:
      return "workspace volume";
    case VolumePurpose.HARNESS_STORE:
      return "harness store volume";
    default:
      return "volume";
  }
}
