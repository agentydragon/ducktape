# Attendant rollout

[Operator guide](README.md) · [Provider boundary](AGENTS.md) · [Configured connections](../cluster/cdk8s/attendant.py)

## Rollout checks

Measure successful reads for the intended account and how often the owner must intervene.
Record failures that require more than one managed document.

1. Exercise redirects, popups, viewer reconnects and concurrent reads. Replace a
   [managed document](README.md#managed-documents) during a read and verify stale
   observations and results cannot reach callers.
2. Restart with one profile stopped and another paused. Verify saved preferences,
   account checks and isolation. **Synthetic profiles only** for destructive reset,
   failed deletion, retry and restart during deletion.
3. Beyond the [image](test_image.py) and [forwarding](webauthn/test_forwarding.py)
   tests, check a real security key with a compatible viewer when prompted.
4. Compare `openai` and `openai-alt` credit grants and `anthropic` organization
   balances with their billing pages. Verify the three scheduled dashboard reads
   and denial outside the [gateway allowlist](../cluster/cdk8s/attendant-nginx.conf.template).
5. Verify [both identities on `openai-main`](README.md#cluster-access) and check
   ChatGPT pagination and renewal alongside OpenAI Platform.
6. Repeat reads after viewer disconnect, Pod restart and real credential renewal
   with tabs in the background. Check session loss and recovery after sign-in.

## Future work

- Check whether useful API requests reveal expired sessions early enough to
  reduce provider polling. Keep detection for idle accounts.
- Add a timestamped last success and failure, an actionable notification on
  transition to an owner problem and automatic resolution after verification.
- Consider owner-only diagnostic recordings of provider traffic. An initial
  proposal keeps unredacted requests and responses for at most 24 hours or
  256 MiB per profile, whichever comes first. Exclude owner windows and login
  flows, separate recordings from logs and metrics, mark truncation and
  provide deletion. Recordings can contain reusable credentials.
- Revisit local session import only if a login warrants platform-specific work.
  Keep incompatible adapters under `x/` in Gaffer until ported or retired.
