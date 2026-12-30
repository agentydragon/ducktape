# Home Assistant next steps

## Recovery

- Set OptiPlex BIOS `AC Recovery` to `Power On` and test actual power loss.
- Add application-consistent backups and replicate off OptiPlex. Keep the
  [crash-consistent PVC copy](config-as-code.md#current-ownership). Drill a
  SeaweedFS restore and record recovery time and data-loss window.
- Make ConfigMap restarts deterministic. Reloader handled onboarding but
  the OIDC-only update required a manual restart.

## Devices and access

- Enroll Companion and verify OIDC callback and session persistence.
- Compare [15 Leroy inventory](notes.md) with current integrations, dashboards,
  automations and device IDs. Keep native OIDC. Migrate Rai’s lights, relay,
  air-quality sensor, presence detector, Wi-Fi desk switch and window contacts.
- Provision the Dreo integration from `cluster/cdk8s/external_creds/dreo-account.sops.yaml`.
  Keep the Secret outside the active Kustomization until consumed.
- Check Withings entries before adding weight and sleep for Haku’s
  `home-assistant-reads` Actions. Provision developer app credentials from
  SOPS and complete interactive cloud sign-in once.
- After stabilization, review Matter Server and ESPHome Device Builder as
  separate workloads.

## Provisioning

- Give ha-mcp a dedicated HA identity. Inventory which calls require admin
  privileges, test them with a non-owner account and document any exceptions
  before moving the ESO source off the owner's token.
- [#6492](https://github.com/agentydragon/ducktape/issues/6492). Compare a derived
  image for OIDC and Dreo, controller-mounted or unpacked OCI artifacts and
  operator-managed components. Preserve pins, rollback and persistent `.storage`.
- Revisit `przemekhys/homeassistant-operator` after alpha if it supports node
  placement, pod customization and component lifecycle.

## Observability

- Verify the ServiceMonitor target. Chart availability, requests, entity
  counts and automation failures in Grafana.
- Define queries and retention before adding InfluxDB or another history store.
  Check recorder coverage first. Keep operational metrics in Prometheus and
  high-cardinality entity history out by default.
