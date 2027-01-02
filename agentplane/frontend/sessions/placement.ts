import { type Session } from "../../controlplane/session_dispatcher/api/session_dispatcher_pb";

export function sessionEnvironmentUid(session: Session | undefined): string | undefined {
  const placement = session?.placement?.kind;
  switch (placement?.case) {
    case "environmentHosted":
      return placement.value.environmentUid;
    case "centralSamplerV1":
      return placement.value.executorEnvironmentUid || undefined;
    default:
      return undefined;
  }
}
