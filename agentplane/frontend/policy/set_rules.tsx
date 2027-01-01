import { Box, Group, Stack, Text } from "@mantine/core";
import type { JSX, ReactNode } from "react";

import type { Credential } from "../../egress/api/egress_rules_pb";
import type { Grant } from "../../policy/api/policy_types_pb";
import { HoverMark } from "../ui/hover_mark";
import { InfoHint } from "../ui/info_hint";
import { MarkGlyph } from "../ui/mark_glyph";
import { BINDING_STATE_MARKS, type BindingStateKind } from "../ui/status_mark";
import { egressResolutionText, hasVisibleEgressResolution, type EgressRuleResolution } from "./metadata";
import { actionMatchingHelp, PolicyRuleRenderer, UNPROFILED_ACTION_HELP } from "./rule_renderer";
import "./set_rules.css";

type RuleKind = Grant["permission"]["case"];

/** A kind of rule as a reader looks for it: the PolicySet dialog's headings and the Identity page's tabs. */
export interface RuleSection {
  /** The Identity page's `tab` query value. */
  key: string;
  title: string;
  kinds: readonly RuleKind[];
}

/** Rule kinds in the order a reader looks for them; a kind this list does not name goes under OTHER_RULES. */
export const RULE_SECTIONS: readonly RuleSection[] = [
  { key: "egress", title: "Egress", kinds: ["http", "postgres"] },
  { key: "git", title: "Git and GitHub", kinds: ["git", "github"] },
  { key: "actions", title: "Auto-approved Actions", kinds: ["autoApprove"] },
  { key: "llm", title: "LLM routes", kinds: ["llmRoute"] },
  { key: "sessions", title: "Sessions and Environments", kinds: ["session", "environment"] },
  { key: "admin", title: "Administration", kinds: ["admin"] },
  { key: "storage", title: "Storage pools", kinds: ["readStoragePoolInventory"] },
];

export const OTHER_RULES: RuleSection = { key: "other", title: "Other rules", kinds: [] };

const NAMED_KINDS = new Set(RULE_SECTIONS.flatMap(({ kinds }) => kinds));

/** The sections these rules fall in, in reading order, each with its rules. */
export function sectionsOf<T>(
  rules: readonly T[],
  kind: (rule: T) => RuleKind
): { section: RuleSection; rules: T[] }[] {
  return [...RULE_SECTIONS, OTHER_RULES]
    .map((section) => ({
      section,
      rules: rules.filter((rule) =>
        section === OTHER_RULES ? !NAMED_KINDS.has(kind(rule)) : section.kinds.includes(kind(rule))
      ),
    }))
    .filter(({ rules: matched }) => matched.length > 0);
}

/** An egress resolution is drawn as the binding state it amounts to. */
const RESOLUTION_STATE: Record<EgressRuleResolution, BindingStateKind> = {
  resolves: "ready",
  refused: "refused",
  unavailable: "pending",
};

function ResolutionMark({ resolution, label }: { resolution: EgressRuleResolution; label: string }): JSX.Element {
  return (
    <HoverMark label={label}>
      <MarkGlyph mark={BINDING_STATE_MARKS[RESOLUTION_STATE[resolution]]} size="small" />
    </HoverMark>
  );
}

function sectionResolutionLabel(resolution: EgressRuleResolution, count: number): string {
  switch (resolution) {
    case "resolves":
      return count === 1 ? "The egress rule resolves" : `All ${count} egress rules resolve`;
    case "refused":
      return count === 1 ? "The egress rule does not grant egress" : `None of the ${count} egress rules grant egress`;
    case "unavailable":
      return "Egress resolution unavailable for this PolicySet version or binding";
  }
}

function actionHelp(rules: readonly Grant[]): string[] {
  const help = new Set<string>();
  for (const { permission } of rules) {
    if (permission.case !== "autoApprove") continue;
    const matching = actionMatchingHelp(permission.value.evaluator.case);
    if (matching) help.add(matching);
    if (permission.value.executionProfileId === undefined) help.add(UNPROFILED_ACTION_HELP);
  }
  return [...help];
}

/** One rule in a list: its place in its set, or where it comes from, and its egress resolution if it has one. */
export interface RuleEntry {
  key: string;
  rule: Grant;
  /** The rule's place in its set, shown in a gutter. */
  index?: number;
  /** Where the rule comes from, shown after it. */
  source?: ReactNode;
  resolution?: EgressRuleResolution;
}

/**
 * The marks and help a list of rules carries once: one egress mark when every egress rule resolves alike, and how
 * Action rules match. `uniform` is null when egress rules differ and so carry their own marks.
 */
function listSummary(entries: readonly RuleEntry[]): { uniform: EgressRuleResolution | null; marks: ReactNode } {
  const resolutions = entries.flatMap(({ resolution }) => (resolution === undefined ? [] : [resolution]));
  const [first] = resolutions;
  const uniform = first !== undefined && resolutions.every((resolution) => resolution === first) ? first : null;
  const help = actionHelp(entries.map(({ rule }) => rule));
  return {
    uniform,
    marks: (
      <>
        {uniform && <ResolutionMark resolution={uniform} label={sectionResolutionLabel(uniform, resolutions.length)} />}
        {help.length > 0 && (
          <InfoHint label="How these rules match">
            <Stack gap={4}>
              {help.map((text) => (
                <Text key={text} size="xs">
                  {text}
                </Text>
              ))}
            </Stack>
          </InfoHint>
        )}
      </>
    ),
  };
}

function RuleRows({
  entries,
  credentials,
  egress,
  uniform,
}: {
  entries: readonly RuleEntry[];
  credentials: ReadonlyMap<string, Credential> | null;
  egress: boolean;
  uniform: EgressRuleResolution | null;
}): JSX.Element {
  const sourced = entries.some(({ source }) => source !== undefined);
  const className = [
    "policy-set-section-list",
    egress && "policy-set-section-list-egress",
    sourced && "policy-set-section-list-sourced",
  ].filter(Boolean);
  return (
    <div className={className.join(" ")}>
      {entries.map(({ key, rule, index, source, resolution }) => (
        <div key={key} className="policy-set-rule" data-rule-index={index}>
          {index !== undefined && (
            <Text span size="xs" ff="monospace" c="dimmed" className="policy-set-rule-index">
              #{index}
            </Text>
          )}
          <PolicyRuleRenderer rule={rule} credentials={credentials} />
          {source !== undefined && <div className="policy-set-rule-source">{source}</div>}
          {uniform === null && resolution !== undefined && (
            <span className="policy-set-rule-mark">
              <ResolutionMark resolution={resolution} label={egressResolutionText(resolution)} />
            </span>
          )}
        </div>
      ))}
    </div>
  );
}

/** Rows that are not policy rules but read like them, each saying where it comes from, in the rule lists' grid. */
export function SourcedRows({
  rows,
}: {
  rows: readonly { key: string; content: ReactNode; source: ReactNode }[];
}): JSX.Element {
  return (
    <div className="policy-set-rules">
      <div className="policy-set-section-list policy-set-section-list-sourced">
        {rows.map(({ key, content, source }) => (
          <div key={key} className="policy-set-rule">
            <div className="policy-rule">{content}</div>
            <div className="policy-set-rule-source">{source}</div>
          </div>
        ))}
      </div>
    </div>
  );
}

/**
 * Rules of one section without a heading, for a view whose tab already names the section: its marks sit on one line
 * above the rows.
 */
export function RuleList({
  entries,
  credentials,
  section,
}: {
  entries: readonly RuleEntry[];
  credentials: ReadonlyMap<string, Credential> | null;
  section: RuleSection;
}): JSX.Element {
  const { uniform, marks } = listSummary(entries);
  return (
    <Stack gap={4} className="policy-set-rules" data-policy-rule-section={section.title}>
      {(uniform !== null || entries.some(({ rule }) => rule.permission.case === "autoApprove")) && (
        <Group gap={6} wrap="nowrap">
          {marks}
        </Group>
      )}
      <RuleRows entries={entries} credentials={credentials} egress={section.key === "egress"} uniform={uniform} />
    </Stack>
  );
}

/**
 * A PolicySet's rules grouped by kind, each numbered by its place in the set. An egress section whose rules all
 * resolve alike carries one mark; otherwise each egress rule carries its own.
 */
export function PolicySetRules({
  rules,
  credentials,
  egressResolution,
}: {
  rules: readonly Grant[];
  credentials: ReadonlyMap<string, Credential> | null;
  egressResolution: (index: number) => EgressRuleResolution;
}): JSX.Element {
  if (rules.length === 0) {
    return (
      <Text size="sm" c="dimmed">
        This PolicySet has no rules.
      </Text>
    );
  }
  const entries = rules.map((rule, index): RuleEntry => ({
    key: String(index),
    rule,
    index,
    resolution: hasVisibleEgressResolution(rule) ? egressResolution(index) : undefined,
  }));
  return (
    <Stack gap="sm" className="policy-set-rules">
      {sectionsOf(entries, ({ rule }) => rule.permission.case).map(({ section, rules: sectionEntries }) => {
        const { uniform, marks } = listSummary(sectionEntries);
        return (
          <Box component="section" key={section.key} data-policy-rule-section={section.title}>
            <Group gap={6} wrap="nowrap" mb={2}>
              <Text component="h3" size="sm" fw={600} m={0}>
                {section.title}
                {sectionEntries.length > 1 && (
                  <Text span size="xs" c="dimmed" fw={400}>
                    {" "}
                    {sectionEntries.length}
                  </Text>
                )}
              </Text>
              {marks}
            </Group>
            <RuleRows
              entries={sectionEntries}
              credentials={credentials}
              egress={section.key === "egress"}
              uniform={uniform}
            />
          </Box>
        );
      })}
    </Stack>
  );
}
