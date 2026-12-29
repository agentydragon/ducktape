# Sampling outside Environments

[Central sampler V1](../sampler/README.md) · [Codex placement decision](../docs/design.md#central-upstream-codex-app-server-rejected)
· [native harness priorities](native_harness_interfaces.md#which-harnesses-run-in-an-environment).

## Claude

Compare independently. Keep CLI compatibility, live provider acceptance
and supported account use separate. No live account change or cutover
authorized.

- [Gated native tools](task_dag.md#claude_remote_execution_spike--gated-native-claude-remote-tools).
  Check the exact build, local switch, account flags and bridge with a
  scripted peer. Capture the next model request after a remote read,
  including root and nested instructions, resume and caller isolation.
  [Protocol and read-state checks](../debug/claude_execution_placement.md#does-this-retain-claudemd-behavior).
- [Central CLI and driver MCP](../debug/claude_execution_placement.md#local-built-ins-and-the-driver-seam).
  Test `--tools ""` with remote replacements. Compare filesystem,
  instructions, permission checks and read-before-edit behavior. A shell
  proxy leaves other built-ins local.
- [Custom subscription sampler](../debug/claude_execution_placement.md#a-custom-sampler-in-front-of-cliproxyapi).
  Establish supported use separately from API translation. Compare
  tool semantics, context loading, caching and continuation.

## Tool access and recovery

[Host choice](task_dag.md#code_mode_host_design--keep-codexs-code-mode-host-or-own-one)
· [attachment policy](session_environment_model.md#explicit-optional-attachments)
· [current recovery contract](../sampler/SPEC.md#runtime-and-effects).

- Make existing targets (including native placement) discoverable.
  Support explicit creation, selection and lazy access. Decide how to
  reuse references across cells — names, serializable handles or
  persistent bindings. Keep starting a cell independent of connectivity.
- Define which identities, generations and process handles survive
  reattachment. Decide whether to expose retained inventory or let
  agents inspect process state. A new connection proves neither loss nor
  continuity. Distinguish idle host loss from interrupted live work.
  Report lost cells and host memory, preserve evidence and never replay
  uncertain effects.
- If changing the host protocol, normalize primitive rejections into
  catchable `Error` objects. Expose `error.observed_output.text`, cursor,
  remote outcome, message and cause. Preserve the partial observation
  without inferring process exit. Keep independent recovery fixes
  separate from host replacement.
- Compare direct tools, Actions, nested JavaScript and provider-native
  programmatic calling on state, cancellation, long waits, notifications
  and multimodal results. Reuse Action authorization, execution and
  outcomes. Offer Actions directly to code. Avoid a second code tool
  where the provider already supplies equivalent behavior.
