# Local inference

Choose a host for private coding and agent sessions. The host guides separate
what the client offers from what we tested, including how many histories stayed warm.

| Host                                              | Start here                                                                             | Evidence                                                           | Configuration                                                                                                    |
| ------------------------------------------------- | -------------------------------------------------------------------------------------- | ------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------- |
| [Wyrm2](wyrm2/README.md) · two RTX 5090s          | Muse for coding, Nano for large inputs, abliterated Qwen4 for concurrent long sessions | [December 25 measurements](wyrm2/runs/2026_12_25_models/README.md) | [Basalt](../cluster/cdk8s/inference/README.md) · [Agentplane and OpenCode](../cluster/cdk8s/agentplane/wyrm2.md) |
| [Rugged](rugged/README.md) · shared laptop memory | MiniCPM5 for interactive use, Qwen4 for warm long sessions                             | [December 23–25 log](rugged/runs/2026_12_23_coding/README.md)      | [llama.cpp](../nix/nixos/hosts/rugged/local_llm_router.nix) · [OpenCode](../nix/home/hosts/rugged-opencode.nix)  |

- [Model and runtime research](research/README.md) links published comparisons to local constraints.
- [Experiment tools](tools/README.md) cover single requests, cache reuse, concurrent sessions and coding checks.
- [Next experiments](TODO.md) tracks unresolved questions across both hosts.
- [Wyrm2 history](wyrm2/history.md) and [Rugged history](rugged/history.md) summarize retired setups and link their exact files in Git.

The [model catalog](../model_catalog/README.md) owns shared route identities.
Deployment settings stay with the cluster and Nix configurations. Update the
host guide when evidence changes a recommendation. Keep each run as a record
of what happened with that version of the model and runtime.
