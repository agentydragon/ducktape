import { Code, Stack, Text } from "@mantine/core";
import type { JSX, ReactNode } from "react";
import * as z from "zod";

import { TextBlock } from "../../ui/text_block";
import { gmailTitles } from "../schemas/gmail_titles";
import { modifyThreadLabelsArguments } from "../schemas/integration_previews";
import { defineCallPreview, definePreview, type CallPreviewProps, type PreviewProps, useCompactPane } from "./entry";
import {
  type GmailRenderer,
  draftHref,
  EmailField,
  GmailLink,
  labelName,
  listArguments,
  systemLabels,
  ThreadTarget,
  useGmailSummaries,
  wrap,
} from "./gmail/common";
import { draftResult, mailReadRenderers, DraftTarget, messageHeader } from "./gmail/mail";
import { labelRenderers } from "./gmail/labels";
import { filterRenderers } from "./gmail/filters";
import { useIntegrationPreviewNames } from "./integration_previews";
import { type ActionPresentation, type CardDecisionProps, expandsForDetails, withTitles } from "./presentation";
import { defineResultPreview, type ResultPreviewProps } from "./result_entry";

const draftArguments = z.strictObject({
  to: z.array(z.string()).min(1),
  subject: z.string(),
  body: z.string(),
  cc: z.array(z.string()).nullish(),
  bcc: z.array(z.string()).nullish(),
  thread_id: z.string().nullish(),
});

type DraftArguments = z.infer<typeof draftArguments>;

const headers = z.array(z.object({ name: z.string(), value: z.string() }));
const messageSummary = z.object({
  snippet: z.string().nullish(),
  payload: z.object({ headers: headers.nullish() }).nullish(),
});

function DraftFields({
  args,
  short = false,
  clamp = false,
}: {
  args: DraftArguments;
  short?: boolean;
  clamp?: boolean;
}): JSX.Element {
  return (
    <>
      <EmailField name="To" value={args.to.join(", ")} />
      <EmailField name="Cc" value={args.cc?.join(", ")} />
      <EmailField name="Bcc" value={args.bcc?.join(", ")} />
      {short ? (
        <Text size="sm" lineClamp={1} style={{ ...wrap, whiteSpace: "pre-wrap" }}>
          {args.body || "(empty body)"}
        </Text>
      ) : (
        <TextBlock text={args.body || "(empty body)"} heading="Message body" format="prose" clamp={clamp} />
      )}
    </>
  );
}

function DraftCollapsed({ args, requestId }: PreviewProps<DraftArguments>): JSX.Element {
  return (
    <Stack gap={4}>
      <Text size="sm" fw={600} style={wrap}>
        {args.subject || "(no subject)"}
      </Text>
      {args.thread_id && <DraftReply id={args.thread_id} requestId={requestId} />}
      <DraftFields args={args} short />
    </Stack>
  );
}

function DraftReply({ id, requestId }: { id: string; requestId?: string }): JSX.Element {
  const names = useIntegrationPreviewNames("gmail", requestId);
  return (
    <Text size="sm">
      Reply in thread <ThreadTarget id={id} subject={names?.get(id)?.trim()} linkInCompact />
    </Text>
  );
}

function DraftCall({
  args,
  result,
  requestId,
  updating = false,
}: CallPreviewProps<DraftArguments, z.infer<typeof draftResult>> & { updating?: boolean }): JSX.Element {
  const subject = messageHeader(result?.message, "subject") || args.subject || "(no subject)";
  return (
    <Stack gap="xs">
      <Text size="sm" fw={600} style={wrap}>
        {result ? <GmailLink href={draftHref(result.id)}>{subject}</GmailLink> : subject}
      </Text>
      <Text size="sm" c="dimmed">
        {result ? "Saved as an unsent draft." : updating ? "Replaces the unsent draft." : "Creates an unsent draft."}
      </Text>
      {args.thread_id && <DraftReply id={args.thread_id} requestId={requestId} />}
      <DraftFields args={args} clamp={result !== undefined} />
    </Stack>
  );
}

const draftPreview = definePreview(draftArguments, DraftCallArguments);
function DraftCallArguments({ args, requestId }: PreviewProps<DraftArguments>): JSX.Element {
  return <DraftCall args={args} requestId={requestId} result={undefined} />;
}

const searchArguments = listArguments.extend({ labelIds: z.array(z.string()).nullish() });

function SearchScope({ args, requestId }: PreviewProps<z.infer<typeof searchArguments>>): JSX.Element {
  const compact = useCompactPane();
  const summaries = useGmailSummaries(!compact && needsLabelLookup(args) ? requestId : undefined);
  return (
    <Stack gap={4}>
      {args.q ? <EmailField name="Query" value={args.q} /> : <Text size="sm">All threads</Text>}
      {!compact && (
        <>
          <EmailField
            name="All labels"
            value={args.labelIds?.map((id) => labelName(id, summaries?.labels)).join(", ")}
          />
          {args.maxResults != null && <Text size="sm">Up to {args.maxResults} threads</Text>}
        </>
      )}
      {args.includeSpamTrash && <Text size="sm">Includes spam and trash</Text>}
      {args.pageToken && <Text size="sm">Continues a previous search</Text>}
    </Stack>
  );
}

function needsLabelLookup(args: z.infer<typeof searchArguments>): boolean {
  return args.labelIds?.some((id) => !systemLabels.has(id)) ?? false;
}

const searchPreview = definePreview(searchArguments, SearchScope);
const searchResult = z
  .object({
    threads: z
      .array(
        z.object({
          id: z.string().min(1),
          snippet: z.string().nullish(),
          messages: z.array(messageSummary).nullish(),
        })
      )
      .nullish(),
    nextPageToken: z.string().nullish(),
    resultSizeEstimate: z.int().nonnegative().nullish(),
  })
  .refine((result) => result.threads != null || result.resultSizeEstimate != null);

function ThreadResults({ result, context }: ResultPreviewProps<z.infer<typeof searchResult>>): JSX.Element {
  const threads = result.threads ?? [];
  const names = useIntegrationPreviewNames(
    "gmail",
    threads.some((thread) => !messageHeader(thread.messages?.[0], "subject")) ? context?.requestId : undefined
  );
  return (
    <Stack gap="xs">
      <Text size="sm" c="dimmed">
        {threads.length === 0
          ? "No threads returned."
          : `${threads.length} ${threads.length === 1 ? "thread" : "threads"} returned`}
      </Text>
      {threads.map((thread) => {
        const message = thread.messages?.[0];
        const snippet = thread.snippet || message?.snippet;
        const title = messageHeader(message, "subject") || names?.get(thread.id) || snippet;
        return (
          <Stack key={thread.id} gap={2}>
            <Text size="sm" fw={600}>
              <ThreadTarget id={thread.id} subject={title} />
            </Text>
            <EmailField name="From" value={messageHeader(message, "from")} />
            <EmailField name="Date" value={messageHeader(message, "date")} />
            {snippet && title !== snippet && (
              <Text size="sm" c="dimmed" style={wrap}>
                {snippet}
              </Text>
            )}
          </Stack>
        );
      })}
      {result.nextPageToken && <Text size="sm">More threads available.</Text>}
    </Stack>
  );
}

const searchPresentation: ActionPresentation = {
  pane: { collapsed: searchPreview, opened: searchPreview },
  details: { arguments: searchPreview, result: defineResultPreview(searchResult, ThreadResults) },
  compactCardExpands: expandsForDetails(searchArguments, (args) => !!args.labelIds?.length || args.maxResults != null),
  offersCardDecisionButtons: (args) => {
    const parsed = searchArguments.safeParse(args);
    return parsed.success && !needsLabelLookup(parsed.data);
  },
};

function LabelChanges({ add, remove }: { add?: string[] | null; remove?: string[] | null }): JSX.Element {
  const compact = useCompactPane();
  const summarize = (labels?: string[] | null): string | undefined =>
    compact && labels && labels.length > 2
      ? `${labels.slice(0, 2).join(", ")} + ${labels.length - 2} more`
      : labels?.join(", ");
  return (
    <>
      <EmailField name="Add" value={summarize(add)} />
      <EmailField name="Remove" value={summarize(remove)} />
    </>
  );
}

function ThreadsRelabel({ args, requestId }: PreviewProps<z.infer<typeof modifyThreadLabelsArguments>>): JSX.Element {
  const names = useIntegrationPreviewNames("gmail", requestId);
  const compact = useCompactPane();
  return (
    <Stack gap={4}>
      <LabelChanges add={args.add} remove={args.remove} />
      {!compact && args.add?.length ? (
        <Text size="sm" c="dimmed">
          Creates missing labels and shows them in the sidebar and message lists.
        </Text>
      ) : null}
      {!args.add?.length && !args.remove?.length && <Text size="sm">No label changes specified.</Text>}
      {args.thread_ids.map((id, index) => (
        <Text size="sm" key={index}>
          <ThreadTarget id={id} subject={names?.get(id)} linkInCompact />
          {!compact && names?.get(id) && (
            <>
              {" "}
              · <Code>{id}</Code>
            </>
          )}
        </Text>
      ))}
    </Stack>
  );
}

const labelRef = z.object({ id: z.string(), name: z.string() });
const relabelResult = z.object({
  thread_count: z.int().nonnegative(),
  added: z.array(labelRef),
  removed: z.array(labelRef),
});
const relabelPreview = definePreview(modifyThreadLabelsArguments, ThreadsRelabel);

function RelabelDecision({ args, requestId, buttons, fallback }: CardDecisionProps): ReactNode {
  const parsed = modifyThreadLabelsArguments.safeParse(args);
  const thread = parsed.success && parsed.data.thread_ids.length === 1 ? parsed.data.thread_ids[0] : undefined;
  const names = useIntegrationPreviewNames("gmail", thread === undefined ? undefined : requestId);
  if (thread === undefined || !names?.get(thread)?.trim() || !parsed.success) return fallback;
  const labels = [...(parsed.data.add ?? []), ...(parsed.data.remove ?? [])];
  const complete =
    labels.length > 0 &&
    labels.length <= 4 &&
    new Set(labels).size === labels.length &&
    labels.every((label) => label.length <= 80 && !!label.trim() && !/[,\r\n]/.test(label));
  return complete ? buttons : fallback;
}

const relabelPresentation: ActionPresentation = {
  fallbackLabel: "Change Gmail thread labels",
  liveCardDecision: { component: RelabelDecision },
  pane: {
    collapsed: definePreview(modifyThreadLabelsArguments, function RelabelSummary(props) {
      const { args } = props;
      return args.thread_ids.length === 1 ? (
        <ThreadsRelabel {...props} />
      ) : (
        <Stack gap={4}>
          <Text size="sm">{args.thread_ids.length} threads</Text>
          <LabelChanges add={args.add} remove={args.remove} />
        </Stack>
      );
    }),
    opened: relabelPreview,
  },
  details: {
    arguments: relabelPreview,
    result: defineResultPreview(relabelResult, ({ result }) => (
      <Stack gap={4}>
        <Text size="sm">
          Updated labels on {result.thread_count} {result.thread_count === 1 ? "thread" : "threads"}.
        </Text>
        <EmailField name="Added" value={result.added.map(({ name }) => name).join(", ")} />
        <EmailField name="Removed" value={result.removed.map(({ name }) => name).join(", ")} />
      </Stack>
    )),
  },
};

const draftPresentation: ActionPresentation = {
  fallbackLabel: "Gmail: Create unsent draft",
  call: defineCallPreview(draftArguments, draftResult, DraftCall),
  pane: { collapsed: definePreview(draftArguments, DraftCollapsed), opened: draftPreview },
  details: {
    arguments: draftPreview,
    result: defineResultPreview(draftResult, ({ result }) => (
      <Text size="sm">
        Saved as an unsent draft.{" "}
        <GmailLink href={draftHref(result.id)}>
          {messageHeader(result.message, "subject") || "Open draft in Gmail"}
        </GmailLink>
      </Text>
    )),
  },
  offersCardDecisionButtons: (args) => draftArguments.safeParse(args).success,
};

const draftUpdateArguments = draftArguments.extend({ draft_id: z.string().min(1) });
type DraftUpdateArguments = z.infer<typeof draftUpdateArguments>;

function DraftUpdateCall({
  args,
  result,
  requestId,
}: CallPreviewProps<DraftUpdateArguments, z.infer<typeof draftResult>>): JSX.Element {
  return (
    <Stack gap="xs">
      {!result && (
        <Text size="sm">
          Replace <DraftTarget id={args.draft_id} requestId={requestId} />
        </Text>
      )}
      <DraftCall args={args} result={result} requestId={requestId} updating />
    </Stack>
  );
}
const draftUpdatePreview = definePreview(draftUpdateArguments, ({ args, requestId }) => (
  <DraftUpdateCall args={args} result={undefined} requestId={requestId} />
));
const draftDeleteArguments = z.strictObject({ draft_id: z.string().min(1) });
const draftDeletePreview = definePreview(draftDeleteArguments, ({ args, requestId }) => (
  <Text size="sm">
    Permanently delete the unsent draft <DraftTarget id={args.draft_id} requestId={requestId} />.
  </Text>
));

const titledRenderers: GmailRenderer[] = [
  [
    "drafts_update",
    {
      call: defineCallPreview(draftUpdateArguments, draftResult, DraftUpdateCall),
      pane: {
        collapsed: definePreview(draftUpdateArguments, (props) => (
          <Stack gap={4}>
            <Text size="sm">
              Replace <DraftTarget id={props.args.draft_id} requestId={props.requestId} />
            </Text>
            <DraftCollapsed {...props} />
          </Stack>
        )),
        opened: draftUpdatePreview,
      },
      details: { arguments: draftUpdatePreview, result: draftPresentation.details?.result },
    },
  ],
  [
    "drafts_delete",
    {
      pane: {
        collapsed: draftDeletePreview,
        opened: draftDeletePreview,
      },
      details: { arguments: draftDeletePreview, emptyResult: <Text size="sm">Unsent draft deleted.</Text> },
    },
  ],
  ...mailReadRenderers,
  ...labelRenderers,
  ...filterRenderers,
  ["threads_list", searchPresentation],
];

const gmailRenderers: ReadonlyMap<string, ActionPresentation> = new Map<string, ActionPresentation>([
  ["drafts_create", draftPresentation],
  ...withTitles(gmailTitles, titledRenderers),
  ["threads_modify_labels", relabelPresentation],
]);

export const gmailPresentationGroup: readonly [string, typeof gmailRenderers] = ["contract:gmail", gmailRenderers];
