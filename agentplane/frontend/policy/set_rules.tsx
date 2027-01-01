import { Box, Group, Stack, Text } from "@mantine/core";
import type { JSX } from "react";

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

/** Rule kinds in the order a reader looks for them; a kind this list does not name goes under Other rules. */
const SECTIONS: { title: string; kinds: readonly RuleKind[] }[] = [
  { title: "Sessions and Environments", kinds: ["session", "environment"] },
  { title: "Egress", kinds: ["http", "postgres"] },
  { title: "Git and GitHub", kinds: ["git", "github"] },
  { title: "Auto-approved Actions", kinds: ["autoApprove"] },
  { title: "LLM routes", kinds: ["llmRoute"] },
  { title: "Administration", kinds: ["admin"] },
  { title: "Storage pools", kinds: ["readStoragePoolInventory"] },
];

const NAMED_KINDS = new Set(SECTIONS.flatMap(({ kinds }) => kinds));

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
    const matching = actionMatchingHelp(permission.value);
    if (matching) help.add(matching);
    if (permission.value.executionProfileId === undefined) help.add(UNPROFILED_ACTION_HELP);
  }
  return [...help];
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
  const indexed = rules.map((rule, index) => ({ rule, index }));
  const sections = [
    ...SECTIONS.map(({ title, kinds }) => ({
      title,
      egress: kinds.includes("http"),
      entries: indexed.filter(({ rule }) => kinds.includes(rule.permission.case)),
    })),
    {
      title: "Other rules",
      egress: false,
      entries: indexed.filter(({ rule }) => !NAMED_KINDS.has(rule.permission.case)),
    },
  ].filter(({ entries }) => entries.length > 0);
  return (
    <Stack gap="sm" className="policy-set-rules">
      {sections.map(({ title, egress, entries }) => {
        const resolutions = entries
          .filter(({ rule }) => hasVisibleEgressResolution(rule))
          .map(({ index }) => egressResolution(index));
        const [first] = resolutions;
        const uniform = first !== undefined && resolutions.every((resolution) => resolution === first) ? first : null;
        const help = actionHelp(entries.map(({ rule }) => rule));
        return (
          <Box component="section" key={title} data-policy-rule-section={title}>
            <Group gap={6} wrap="nowrap" mb={2}>
              <Text component="h3" size="sm" fw={600} m={0}>
                {title}
                {entries.length > 1 && (
                  <Text span size="xs" c="dimmed" fw={400}>
                    {" "}
                    {entries.length}
                  </Text>
                )}
              </Text>
              {uniform && (
                <ResolutionMark resolution={uniform} label={sectionResolutionLabel(uniform, resolutions.length)} />
              )}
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
            </Group>
            <div className={`policy-set-section-list${egress ? " policy-set-section-list-egress" : ""}`}>
              {entries.map(({ rule, index }) => (
                <div key={index} className="policy-set-rule" data-rule-index={index}>
                  <Text span size="xs" ff="monospace" c="dimmed" className="policy-set-rule-index">
                    #{index}
                  </Text>
                  <PolicyRuleRenderer rule={rule} credentials={credentials} />
                  {uniform === null && hasVisibleEgressResolution(rule) && (
                    <span className="policy-set-rule-mark">
                      <ResolutionMark
                        resolution={egressResolution(index)}
                        label={egressResolutionText(egressResolution(index))}
                      />
                    </span>
                  )}
                </div>
              ))}
            </div>
          </Box>
        );
      })}
    </Stack>
  );
}
