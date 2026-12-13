import type { JSX } from "react";
import { Code, Stack, Text } from "@mantine/core";

import { githubTitles } from "../../schemas/github/titles";
import { type ActionPresentation, expandsForDetails } from "../presentation";
import { definePreview, type ArgumentsPreview, useCompactPane } from "../entry";
import { Field } from "./display";
import { pullRequestSearchResults } from "./receipts";
import {
  type SearchPullRequestsArguments,
  zSearchPullRequestsArguments,
} from "../../schemas/github/search_pull_requests";

function SearchPullRequestsLabel(): JSX.Element {
  return (
    <Text size="sm" fw={600}>
      {githubTitles.search_pull_requests}
    </Text>
  );
}

function SearchPullRequestsArgumentsView({ args }: { args: SearchPullRequestsArguments }): JSX.Element {
  const compact = useCompactPane();
  const repository =
    args.owner && args.repo && !/(^|\W)repo:\S+/.test(args.query) ? `${args.owner}/${args.repo}` : undefined;
  return (
    <Stack gap={2}>
      <Text size="sm" style={{ overflowWrap: "anywhere" }}>
        Query <Code style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{args.query}</Code>
      </Text>
      {repository && (
        <Text size="sm" style={{ overflowWrap: "anywhere" }}>
          Repository <Code>{repository}</Code>
        </Text>
      )}
      {!compact && (
        <>
          <Field name="Page" value={args.page} />
          <Field name="Page size" value={args.perPage} />
        </>
      )}
    </Stack>
  );
}

export function offersCardDecisionButtonsSearchPullRequests(args: unknown): boolean {
  return zSearchPullRequestsArguments.safeParse(args).success;
}

export const searchPullRequestsLabel: ArgumentsPreview = definePreview(
  zSearchPullRequestsArguments,
  SearchPullRequestsLabel
);
export const searchPullRequestsCompactArguments: ArgumentsPreview = definePreview(
  zSearchPullRequestsArguments,
  SearchPullRequestsArgumentsView
);
export const searchPullRequestsPresentation: ActionPresentation = {
  label: searchPullRequestsLabel,
  pane: { collapsed: searchPullRequestsCompactArguments, opened: searchPullRequestsCompactArguments },
  details: { arguments: searchPullRequestsCompactArguments, result: pullRequestSearchResults },
  offersCardDecisionButtons: offersCardDecisionButtonsSearchPullRequests,
  compactCardExpands: expandsForDetails(
    zSearchPullRequestsArguments,
    (args) => args.page !== undefined || args.perPage !== undefined
  ),
};
