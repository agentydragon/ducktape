import { create } from "@bufbuild/protobuf";

import { LangfuseSearchSettingsSchema, type LangfuseSearchSettings } from "../../app_service_pb";

export const LANGFUSE_SEARCH_SETTINGS: LangfuseSearchSettings = create(LangfuseSearchSettingsSchema, {
  baseUrl: "https://langfuse.test.invalid",
  projectId: "test-project",
  sessionMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id",
  sandboxIdentityMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity",
  sandboxIdentityUidMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid",
});
