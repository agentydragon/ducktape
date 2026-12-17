# GitHub API observation proxy (parked)

Retired 2026-11-09: no cluster or host wiring remains. Mimir showed it inert — the cloud
batch-status block fired only on 2026-09-06/07 (627 requests, wyrm2), wyrm2 sent almost
nothing afterwards, and rugged's last traffic was 2026-10-14.

Layout:

- `central/`: the mitmproxy-based service and its tests.
- `host/`: workstation trust preparation script.
- `nix/`: Home Manager module and pinned public interception CA (not imported by any host).
- `nix/recorder/`: NixOS module for the node-wide bpftrace connection recorder and `ss` socket
  snapshots (formerly enabled on wyrm2 and rugged; host logs under `/var/log/tcp-connect-recorder/`).
- `k8s/`: hand-written kustomization inputs and the design README. Generated manifests,
  SOPS client credentials and the Flux image-automation entry were deleted.
- `../../../cluster/cdk8s/x/github_api_proxy/`: cdk8s generator and Flux Kustomization.
- `debug/github_graphql_exhaustion/`: the #5213 investigation.
- `../github_api_capture/`: capture reporting scripts.

The proxy and chart tests run in routine CI, including the test that starts the proxy image.
To build the image or run the tests directly:

```sh
bbr build //devinfra/x/github_proxy/central:image
bbr test //devinfra/x/github_proxy/central:tests //cluster/cdk8s/x/github_api_proxy:test_proxy
```

Reviving needs: re-add the generator to `cluster/cdk8s/generate_manifests.py`, regenerate the
Flux and image-automation outputs, restore `image_targets.json` and
`cluster/cdk8s/external_secrets/config.py` entries, mint new client credentials with
per-host `.sops.yaml` rules (admin, `cluster-secrets`, that host's user key), and import
the Nix module in `nix/home/home.nix`, and import `nix/recorder/github-api-recorder.nix` in a
NixOS host with `ducktape.githubApiRecorder.enable = true`.
