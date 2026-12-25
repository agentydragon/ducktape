# OpenClaw image

`gateway.nix` builds the stable OpenClaw gateway from nix-openclaw's pinned
npm-package and source metadata, then applies the downstream dist patch and
install fixups described there.
[`default.nix`](default.nix) packages the gateway with the proxy preload,
Matrix and Brave runtime plugins, and the command-line toolset for the
[parked public-coder agent](../cluster/parked/public-coder-agent/README.md#resuming).
The archive still has the old Forgejo image name. Follow the revival
instructions before publishing it.

Build the image locally with

```bash
nix build .#openclaw-image
```

The OpenClaw release and npm dependency lock follow the pinned nix-openclaw
revision. Review the release-specific dist patch and build the image for each
gateway update.
