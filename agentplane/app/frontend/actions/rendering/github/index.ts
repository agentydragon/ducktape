import { githubTitles } from "../../schemas/github/titles";
import type { GitHubRenderer } from "./display";
import type { ActionPresentation } from "../presentation";
import { workflowRenderers } from "./workflows";
import { githubMetadataRenderers } from "./metadata";
import { discoveryRenderers } from "./discovery";
import { repositoryRenderers } from "./repository_reads";
import { issueRenderers } from "./issues";
import { reviewRenderers } from "./reviews";
import { createBranchPresentation } from "./create_branch";
import { createOrUpdateFilePresentation } from "./create_or_update_file";
import { createPullRequestPresentation } from "./create_pull_request";
import { deleteFilePresentation } from "./delete_file";
import { pushFilesPresentation } from "./push_files";
import { searchPullRequestsPresentation } from "./search_pull_requests";
import { updatePullRequestPresentation } from "./update_pull_request";
import { updatePullRequestBranchPresentation } from "./update_pull_request_branch";

const titledRenderers: GitHubRenderer[] = [
  ...issueRenderers,
  ...reviewRenderers,
  ...repositoryRenderers,
  ...discoveryRenderers,
  ...workflowRenderers,
  ...githubMetadataRenderers,
  ["update_pull_request_branch", updatePullRequestBranchPresentation],
  ["search_pull_requests", searchPullRequestsPresentation],
];

const githubRenderers: ReadonlyMap<string, ActionPresentation> = new Map<string, ActionPresentation>([
  ...titledRenderers.map(([name, presentation]): GitHubRenderer => [
    name,
    { ...presentation, fallbackLabel: githubTitles[name] },
  ]),
  ["create_or_update_file", createOrUpdateFilePresentation],
  ["push_files", pushFilesPresentation],
  ["delete_file", deleteFilePresentation],
  ["update_pull_request", updatePullRequestPresentation],
  ["create_branch", createBranchPresentation],
  ["create_pull_request", createPullRequestPresentation],
]);

export const githubPresentationGroup: readonly [string, typeof githubRenderers] = ["contract:github", githubRenderers];
