# Environment and Session presets

Status: **implemented by PR [#5648](https://github.com/agentydragon/ducktape/pull/5648)**.
This is an integration-app feature, not a new Agentplane runtime authority.

## Outcome

An operator can launch a useful agent without reconstructing its environment and session settings by
hand, while retaining the existing free-form controls. Selecting a preset fills fields; it does not
lock them or grant capabilities beyond the caller's authority.

The first concrete preset is `public-coder`: a Codex runner Environment acting as the `public-coder` Identity, whose
binding names the `basic` and `github-agentydragon-agent` egress `PolicySet`s among others, a runner-owned workspace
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

A `SessionPreset` owns what is selected when a native Session is opened:

- harness and model;
- appended standing instructions; and
- a one-time setup script run from the resolved Session working directory; and
- native session options exposed by the integration app.

An EnvironmentPreset may name one default SessionPreset. This is one explicit association, not arbitrary
preset inheritance. Preset definitions, Environment-to-preset bindings, and override intent belong to
the integration app's product layer. Agentplane runtime APIs receive the resolved concrete
configuration and remain unaware of preset names.

## Live binding

The Environment annotation stores the EnvironmentPreset name, an optional SessionPreset override, and only
the operator's explicit environment-level Session edits. Later Sessions resolve against the currently
configured presets, so a changed preset changes future defaults without overwriting a field the
operator customized. With no SessionPreset override, an Environment follows the default SessionPreset its
EnvironmentPreset names. A Session keeps the effective configuration it was opened with.

## Resolution

The precedence is:

```text
explicit launch field > live preset field > platform default
```

At the Environment level:

```text
EnvironmentPreset + Environment overrides
```

At the Session level:

```text
selected SessionPreset + Environment Session overrides + Session overrides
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

## UX

Keep the existing `Create Environment` and `Launch Session` flows, adding an optional preset selector.
Selecting an EnvironmentPreset fills both the Environment fields and its inherited SessionPreset fields; every
normal field remains editable.

Add a `Create Environment and Launch Session` action for the common case. Creating only an Environment stores
the live preset binding and the edited defaults. Launching a Session later starts from the Environment's
current effective Session defaults, while per-Session edits remain local to that Session.

An existing Environment page shows the bound preset and whether its Session default is inherited or
overridden, for example `Public coder · inherited`.

## Deferred

- General-purpose capability/access profiles.
- Arbitrary preset inheritance graphs.
- Preset editing UI and rollout approval workflows.
- OpenClaw/Matrix migration.
- Per-preset credential authority or a new policy DSL.
