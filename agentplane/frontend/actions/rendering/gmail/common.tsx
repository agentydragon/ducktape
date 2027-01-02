import { Anchor, Code, Text } from "@mantine/core";
import { useQuery } from "@tanstack/react-query";
import type { JSX, ReactNode } from "react";
import * as z from "zod";

import type { GetGmailResourceSummariesResponse } from "../../../../action_service/api/operator_action_service_pb";
import { GmailIcon } from "../../../ui/brand_icons";
import { getGmailResourceSummaries } from "../../client";
import type { gmailTitles } from "../../schemas/gmail_titles";
import { type ArgumentsPreview, type CallPreview, useCompactPane } from "../entry";
import { type ActionPresentation, expandsForRejectedArguments } from "../presentation";
import type { ResultPreview } from "../result_entry";

export type GmailRenderer = [keyof typeof gmailTitles, ActionPresentation];

export const gmail = "https://mail.google.com/mail/u/0/";
export const threadHref = (id: string) => `${gmail}#all/${encodeURIComponent(id)}`;
export const draftHref = (id: string) => `${gmail}#drafts?compose=${encodeURIComponent(id)}`;
export const wrap = { overflowWrap: "anywhere" } as const;

export function GmailLink({
  href,
  children,
  linkInCompact = false,
}: {
  href: string;
  children: ReactNode;
  linkInCompact?: boolean;
}): JSX.Element {
  const compact = useCompactPane();
  if (compact && !linkInCompact) return <>{children}</>;
  return (
    <Anchor href={href} target="_blank" rel="noreferrer" inherit style={wrap}>
      <GmailIcon />
      {children}
    </Anchor>
  );
}

export function ThreadTarget({
  id,
  subject,
  linkInCompact,
}: {
  id: string;
  subject?: string | null;
  linkInCompact?: boolean;
}): JSX.Element {
  return (
    <GmailLink href={threadHref(id)} linkInCompact={linkInCompact}>
      {subject || <Code>{id}</Code>}
    </GmailLink>
  );
}

export const systemLabels: ReadonlyMap<string, string> = new Map([
  ["INBOX", "Inbox"],
  ["SPAM", "Spam"],
  ["TRASH", "Trash"],
  ["UNREAD", "Unread"],
  ["STARRED", "Starred"],
  ["IMPORTANT", "Important"],
  ["SENT", "Sent"],
  ["DRAFT", "Drafts"],
  ["CATEGORY_PERSONAL", "Primary"],
  ["CATEGORY_SOCIAL", "Social"],
  ["CATEGORY_PROMOTIONS", "Promotions"],
  ["CATEGORY_UPDATES", "Updates"],
  ["CATEGORY_FORUMS", "Forums"],
]);

export function EmailField({ name, value }: { name: string; value?: string | null }): JSX.Element | null {
  return value ? (
    <Text size="sm" style={wrap}>
      <Text component="span" fw={600} inherit>
        {name}
      </Text>{" "}
      {value}
    </Text>
  ) : null;
}

const emptyArguments = z.strictObject({});

export function settingsList(result: ResultPreview): ActionPresentation {
  return settingsRead({ schema: emptyArguments, render: () => null }, result);
}

export function settingsRead(args: ArgumentsPreview, result: ResultPreview, call?: CallPreview): ActionPresentation {
  return {
    pane: { collapsed: args },
    details: { arguments: args, result },
    call,
    compactCardExpands: expandsForRejectedArguments(args.schema),
    offersCardDecisionButtons: (input) => args.schema.safeParse(input).success,
  };
}

export const idArguments: z.ZodObject<{ id: z.ZodString }> = z.strictObject({ id: z.string().min(1) });
export const listArguments: z.ZodObject<{
  q: z.ZodOptional<z.ZodNullable<z.ZodString>>;
  maxResults: z.ZodOptional<z.ZodNullable<z.ZodNumber>>;
  pageToken: z.ZodOptional<z.ZodNullable<z.ZodString>>;
  includeSpamTrash: z.ZodOptional<z.ZodNullable<z.ZodBoolean>>;
}> = z.strictObject({
  q: z.string().nullish(),
  maxResults: z.int().nonnegative().nullish(),
  pageToken: z.string().nullish(),
  includeSpamTrash: z.boolean().nullish(),
});

export function useGmailSummaries(
  requestId?: string,
  scope: "request" | "receipt" = "request"
): GetGmailResourceSummariesResponse | undefined {
  return useQuery({
    queryKey: ["action-gmail-resource-summaries", requestId, scope],
    queryFn: ({ signal }) => getGmailResourceSummaries(requestId ?? "", signal),
    enabled: Boolean(requestId),
    retry: false,
    staleTime: 30_000,
  }).data;
}

export function labelName(id: string, labels?: readonly { id: string; title: string }[]): string {
  return systemLabels.get(id) ?? labels?.find((label) => label.id === id)?.title ?? id;
}
