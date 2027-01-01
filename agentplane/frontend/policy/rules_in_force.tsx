import { equals } from "@bufbuild/protobuf";
import { Text } from "@mantine/core";
import { Fragment, type JSX } from "react";

import type { Credential } from "../../egress/api/egress_rules_pb";
import { GrantSchema, type Grant } from "../../policy/api/policy_types_pb";
import { BoundSetBadge, type BoundSet } from "./effective_sets";
import { hasVisibleEgressResolution, type EgressRuleResolution } from "./metadata";
import { RuleList, type RuleSection } from "./set_rules";

/** A rule's place in a bound set. */
export interface RuleSource {
  set: BoundSet;
  index: number;
}

export interface RuleInForce {
  rule: Grant;
  /** Every set that holds this rule, in set name order. */
  sources: RuleSource[];
  /** For an egress rule: it resolves when any source's binding resolves it. */
  resolution: EgressRuleResolution | undefined;
}

function combinedResolution(resolutions: readonly EgressRuleResolution[]): EgressRuleResolution {
  if (resolutions.includes("resolves")) return "resolves";
  return resolutions.includes("unavailable") ? "unavailable" : "refused";
}

/** The rules of every bound set, in set then rule order; a rule that several sets hold alike is one entry. */
export function rulesInForce(sets: readonly BoundSet[]): RuleInForce[] {
  const rules: { rule: Grant; sources: RuleSource[] }[] = [];
  for (const set of sets) {
    (set.policySet.spec?.grants ?? []).forEach((rule, index) => {
      const same = rules.find((entry) => equals(GrantSchema, entry.rule, rule));
      if (same) same.sources.push({ set, index });
      else rules.push({ rule, sources: [{ set, index }] });
    });
  }
  return rules.map(({ rule, sources }) => ({
    rule,
    sources,
    resolution: hasVisibleEgressResolution(rule)
      ? combinedResolution(sources.map(({ set, index }) => set.egressResolution(index)))
      : undefined,
  }));
}

/** One set a rule comes from, and the rule's places in it (`2` or `0–3`). */
export interface SourceEntry {
  name: string;
  /** The bound set, when known, so its name opens it. */
  set: BoundSet | undefined;
  indices: string;
}

/** Where a rule comes from: each set's name, which opens the set, and the rule's place in it. */
export function RuleSources({ sources }: { sources: readonly SourceEntry[] }): JSX.Element {
  return (
    <Text size="xs" c="dimmed">
      {sources.map(({ name, set, indices }, position) => (
        <Fragment key={name}>
          {position > 0 && " · "}
          <span>
            {set ? <BoundSetBadge set={set} link /> : name}{" "}
            <Text span size="xs" ff="monospace" className="policy-set-rule-index">
              #{indices}
            </Text>
          </span>
        </Fragment>
      ))}
    </Text>
  );
}

/** One kind of rule in force, each row naming where it comes from. */
export function RulesInForceList({
  rules,
  section,
  credentials,
}: {
  rules: readonly RuleInForce[];
  section: RuleSection;
  credentials: ReadonlyMap<string, Credential> | null;
}): JSX.Element {
  return (
    <RuleList
      section={section}
      credentials={credentials}
      entries={rules.map(({ rule, sources, resolution }) => ({
        key: sources.map(({ set, index }) => `${set.name}#${index}`).join(" "),
        rule,
        source: (
          <RuleSources sources={sources.map(({ set, index }) => ({ name: set.name, set, indices: String(index) }))} />
        ),
        resolution,
      }))}
    />
  );
}
