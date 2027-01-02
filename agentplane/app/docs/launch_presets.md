# Environment and Session presets

This is an integration-app feature, not a new Agentplane runtime authority.

## Outcome

An operator can launch a useful agent without reconstructing its Environment settings by hand, while
retaining the existing free-form controls. Selecting a preset fills Environment fields; it does not
lock them or grant capabilities beyond the caller's authority. A later Session starts from its
Environment's configured SessionPreset and keeps its own editable fields.

The first concrete preset is `public-coder`: a Codex runner Environment acting as the `public-coder` Identity, whose
binding names the `baseline` and `github-agentydragon-agent` `PolicySet`s among others, a runner-owned workspace
initialization script, and a Codex Session default. Staging also publishes `public-coder-ducktape` and
`public-coder-ducktape-ssd`; the latter allocates its Volumes in the SSD pool while
retaining the same Identity and Session setup. Each group of staging presets acts as one Identity (`public-coder`,
`haku`, `finance-agent`), so a group's Sessions can send each other inbox messages without a grant. Binding the
`send-to-<group>` `PolicySet` lets another Identity's Sessions send inbox messages to that group's Sessions; no binding
names one yet.

## Split and ownership

An `EnvironmentPreset` owns what is established by or needed to initialize an Environment:

- what it runs on: `kubernetes_pod` with its resources, or `kubernetes_vm`;
- the Identity a launch acts as: `existing_identity` names an existing Identity, which the launch leaves
  unchanged; `new_identity.policy_sets` lists the egress and Action `PolicySet`s each launch's new Identity is
  prefilled with, editable at launch and written as one `PolicyBinding` per launched Environment;
- persistent workspace/runtime settings.

Every launch attaches a workspace and a harness store. A preset can fill in the pool and size of new ones:

```yaml
workspace: { pool_name: builds, capacity_bytes: "21474836480" }
harness_store: { pool_name: durable, capacity_bytes: "8000000000" }
```

Use a positive byte count. The form displays the example workspace as 20 GiB
and the harness store as 8000000000 bytes. The form picks the layouts: a Pod's workspace is a
directory tree and a VM's a block filesystem. Without a slot's defaults, the operator chooses its pool. The form resolves
pool names to UIDs through the operator's pool inventory. A retry uses the
original UIDs even if a pool name has since been reused. Roll out app support
and provision the pools before enabling these defaults.

A `SessionPreset` supplies defaults when a Session is opened:

- harness and model;
- appended standing instructions;
- a one-time setup script run from the resolved Session working directory; and
- Session options exposed by the integration app; and
- for Sampler Sessions without an Environment, an existing Identity or a new Identity's PolicySets.

An Environment-free Sampler preset cannot explicitly set `cwd` or `setup_script`, including an empty
string. Omitting `cwd` leaves the hosted protobuf default available to native launches; the App does
not apply that default to Environment-free Sessions. An attached Sampler preset still referenced by
an EnvironmentPreset can retain those fields if it has no Identity choice of its own.

An EnvironmentPreset names one default SessionPreset. This is one explicit association, not arbitrary
preset inheritance. Preset definitions live in app configuration. EnvironmentService stores the
EnvironmentPreset label but does not resolve it; runtime APIs receive resolved concrete configuration
and remain unaware of preset names. Broader ownership and persistence of per-Environment Session
settings remain open in the [App TODO](../TODO.md).

## Live binding

EnvironmentService stores the EnvironmentPreset label with the concrete Environment choices. It does
not store a SessionPreset override or Environment-level Session edits. At each Session creation, the
app resolves the label against its current catalog and applies that EnvironmentPreset's SessionPreset
before the Session's explicit fields. The selected `session_preset` overrides that association.
Without an Environment the caller supplies an Identity UID and may select a SessionPreset directly.
A catalog change affects future Sessions; an existing Session
keeps the configuration it was opened with. The ownership and persistence of any broader per-Environment
Session configuration remain an open design question in the [App TODO](../TODO.md).

## Resolution

The precedence is:

```text
explicit launch field > live preset field > platform default
```

At Environment creation:

```text
EnvironmentPreset + Environment overrides
```

At Session creation:

```text
selected SessionPreset + Session overrides
```

A list supplied explicitly replaces the preset list. An explicit empty value clears a preset field
where the field is nullable. Omitted fields remain eligible for preset defaults. The same launch
fields remain available when no preset is selected.

## Update rules

Preset configuration is live: a bound Environment is resolved against the currently configured presets
for each Session creation.

- New Session defaults update automatically.
- Existing Sessions do not change.
- Mutable egress/runtime settings update only through existing supported runtime operations.
- An Environment naming an EnvironmentPreset that is no longer configured makes
  `AppService.CreateSession` return `failed_precondition`; the Environment is neither
  deleted nor mutated. The browser selects creation presets from the app's configured catalog;
  EnvironmentService stores the submitted preset label, which is resolved at Session creation.

## Session setup

The app includes the selected Session setup source
in logical `CreateSession`; the Dispatcher returns the Session resource and its current materialization
status while the placement owner handles setup. Setup output and its result become typed events in the
Session's durable history. The owner creates the resolved `SessionSpec.cwd` and invokes `/bin/sh -eu`
there. A successful exit starts the harness in that same directory. Owner acceptance does not mean
setup has finished. A failed or interrupted setup leaves a readable Session and workspace, but cannot
be retried in that Session; the operator starts a new Session. Haku and Finance presets use this
mechanism to create independent repository checkouts per Session. The platform mechanism has no
Git-specific fields. A public ducktape preset's setup script is the product-specific layer that
configures the upstream and bot-fork remotes and selects the fork for `bbr`.

## Current UX

See the [frontend contract](../../frontend/SPEC.md#session-creation) for preset links, editable
fields and Session defaults.

A combined **Create Environment and Launch Session** action and an existing-Environment display of
the bound preset and whether Session defaults are inherited or overridden remain proposals in the
[frontend TODO](../../frontend/TODO.md#environment-preset-ux).

## Deferred

- General-purpose capability/access profiles.
- Arbitrary preset inheritance graphs.
- Preset editing UI and rollout approval workflows.
- OpenClaw/Matrix migration.
- Per-preset credential authority or a new policy DSL.
