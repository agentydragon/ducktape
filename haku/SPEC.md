# Haku — SPEC

Haku scans sources such as Plaid, the cluster and repositories in the
background. It researches and cross-references findings, then surfaces
concise, value-ranked recommendations in its UI. Approval hands work to a
separate executor under its own permissions, for example via a prepared
prompt. [Scoped actions](PLAN.md#scoped-actions) remain a proposal.

The [Console](console/README.md#historical-tool-call-data) retains historical
tool calls for audit. It has no tool-call interface. The
[routine launcher](console/README.md#capability-tier) is a separate capability.
