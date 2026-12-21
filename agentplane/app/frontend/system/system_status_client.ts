import type { Timestamp } from "@bufbuild/protobuf/wkt";

import { type GetJournalStatsResponse, SystemComponentState, type SystemComponentStatus } from "../../app_service_pb";
import { appServiceClient } from "../transport/app_service_client";

/** A component status whose state is known and whose check time is present. */
export type CheckedComponentStatus = SystemComponentStatus & { checkedAt: Timestamp };

export async function getSystemStatus(): Promise<CheckedComponentStatus[]> {
  const response = await appServiceClient.getSystemStatus({});
  return response.components.map((component) => {
    if (component.state !== SystemComponentState.OK && component.state !== SystemComponentState.DOWN)
      throw new Error(`App status returned an unknown system component state (${component.state}).`);
    const checkedAt = component.checkedAt;
    if (checkedAt === undefined) throw new Error("System status omitted a component check time.");
    return { ...component, checkedAt };
  });
}

export async function getJournalStats(): Promise<GetJournalStatsResponse> {
  return appServiceClient.getJournalStats({});
}
