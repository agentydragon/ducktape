#!/usr/bin/env bash
# Compare rendered declarations with the installed CRD, supplied as JSON on stdin.
set -euo pipefail

manifest=${1:?pass the generated staging manifest}
schemas=$(mktemp -d)
trap 'rm -rf "$schemas"' EXIT

# Kubernetes prunes unknown fields. Fail on them here, except in open maps
# and embedded schemas (e.g. an argumentSchema evaluator).
jq -e '
  select(.metadata.name == "policysets.agentplane.m.allegedly.works")
  | .spec.versions[] | select(.name == "v1alpha1" and .served)
  | .schema.openAPIV3Schema
  | select(.properties.spec.properties.forProvider)
  | walk(if type == "object" and has("properties") and
            (has("additionalProperties") | not) and
            (."x-kubernetes-preserve-unknown-fields" != true)
         then .additionalProperties = false else . end)
' >"$schemas/policyset-v1alpha1.json"

# The manifest also contains unrelated objects. Never accept a run that
# skipped PolicySets, including when their API version changes.
kubeconform -schema-location "$schemas/{{.ResourceKind}}-{{.ResourceAPIVersion}}.json" \
  -ignore-missing-schemas -verbose -output json "$manifest" \
  | jq -er '
    [.resources[] | select(.kind == "PolicySet")] as $sets
    | [$sets[] | select(.version != "agentplane.m.allegedly.works/v1alpha1" or .status != "statusValid")] as $failed
    | if ($sets | length) == 0 then error("No PolicySets found")
      elif ($failed | length) > 0 then error($failed[0] | tostring)
      else "\($sets | length) PolicySets match the installed schema" end
  '
