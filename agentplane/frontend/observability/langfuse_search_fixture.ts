import { create } from "@bufbuild/protobuf";

import { LangfuseSearchSchema, type LangfuseSearch } from "../../app/public_config_pb";

export const LANGFUSE_SEARCH_SETTINGS: LangfuseSearch = create(LangfuseSearchSchema, {
  baseUrl: "https://langfuse.test.invalid",
  projectId: "test-project",
  sessionMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id",
  environmentIdentityMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity",
  environmentIdentityUidMetadataKey: "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid",
});
