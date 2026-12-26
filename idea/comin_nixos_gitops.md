# Pull-based NixOS updates

Evaluate [comin](https://github.com/nlewo/comin) for hosts that should
reconcile from Git without CI push access. The original targets were the
[parked agent VM](../cluster/parked/agent-box/README.md) and a
[retired pod experiment](../x/codex_pod_image/deploy/README.md).
The proposal applies at the NixOS system layer.

- Import `comin.nixosModules.comin`. Configure `services.comin.enable` and
  `services.comin.remotes` with a repository URL and tracked branch.
  Match `nixosConfigurations.<hostname>` in the [flake](../flake.nix).
  Recheck upstream module options, polling interval and private Git auth.
- Select an active trial host and decide which [manual switches](../nix/README.md)
  to replace. Test in-place activation with a running agent session.
  Service restarts may interrupt it even when the VM stays up.
- Compare a dedicated deployment branch, signature verification and testing
  branches before allowing automatic activation from a busy repository.
  Evaluate local or redundant remotes, profile rollback, host migration
  and Prometheus monitoring. Upstream support room `#nixos-comin:matrix.org`.
