# Home Assistant configuration

## Current ownership

- [cdk8s](../cluster/cdk8s/home_assistant/app.py) mounts
  [`configuration.yaml`](../cluster/k8s/home-assistant/app/configuration.yaml.conf)
  from a ConfigMap via `subPath`. Verify the pod restarted after file changes.
  The [init container](provisioner/components/install.py) installs pinned
  components including OIDC and Dreo and preserves mutable configuration.
- [Crossplane](../cluster/cdk8s/home_assistant/installation.py) handles
  onboarding, HTTP and core settings. It manages the read-only Agentplane
  user and its token, and the owner's token for ha-mcp.
  ESO supplies the reader's password and copies each token to its consumer.
  On a fresh volume, HA rejects forwarded requests until the provider
  configures proxy trust. [Caddy](../cluster/k8s/home-assistant/app/Caddyfile)
  omits forwarding headers for the bootstrap API paths on the full Service
  DNS name from the pod subnet. HA sees these calls as loopback, including
  after setup. The public hostname and short Service name retain forwarding.
  Keep `.storage/` on the persistent volume and out of Git. It includes
  credentials, integration entries, registries and UI-created helpers.
- [VolSync](../cluster/cdk8s/home_assistant/backup.py) copies the config PVC
  via Restic to SeaweedFS. [Recorder history](../cluster/cdk8s/home_assistant/db.py)
  has separate CNPG base backups and WAL. [Restore follow-ups](TODO.md#recovery).

## Porting the legacy packages

[Room inventory](notes.md) · [Retained YAML](packages/rai)

For Git-managed helpers, define them in YAML from the start. Packages can
group automations, scripts, scenes, template sensors, helpers, groups and
customizations by feature. Lovelace needs YAML mode for tracked dashboards.
To use the old package layout, mount the files and enable inclusion under
the existing `homeassistant` mapping.

```yaml
homeassistant:
  packages: !include_dir_named packages/
```

Check config-flow integrations separately. A YAML check cannot validate
UI state or all custom-component dependencies. Reload supported domains
with `homeassistant.reload_all`. Restart for new components and HTTP changes.

## Sync options surveyed in March 2026

The cluster mounts files directly. If repository sync becomes necessary:

- Prefer linking a monorepo subdirectory into `/config/packages/` or sparse
  checkout. A webhook could pull and reload. Keep mutable state separate.
- `core_git_pull` can restart after every pull and misconfiguration risks
  wiping `/config` ([addons #1690](https://github.com/home-assistant/addons/issues/1690)).
  `git-ha-ppens` expects the entire repo at `/config`.
- `frenck/action-home-assistant` runs `hass --script check_config` with
  `fakesecrets.yaml` in CI. [Frenck](https://github.com/frenck/home-assistant-config)
  and [Bas Nijholt](https://github.com/basnijholt/home-assistant-config) have example layouts.
