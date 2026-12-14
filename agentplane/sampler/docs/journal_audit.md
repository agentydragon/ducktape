# Sampler journal eligibility audit

`central-sampler audit-journal` is an operator-run, read-only preview for the journal retention
proposal. It compares Sampler's completed-export checkpoint with the configured History destination,
then verifies each candidate `EventEntry` against the retained History row or packed block.

Run the command from a trusted operator shell with read-only database credentials for both services.
The History database URL is supplied only through the environment; it is not accepted as a flag or
written to logs. The Sampler URL comes from the existing Sampler settings file or
`AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL` override.

```bash
export AGENTPLANE_HISTORY_DATABASE_URL='postgres://…'
bazelisk run //agentplane/sampler/cmd:main_bin -- audit-journal \
  --config /path/to/central-sampler-settings.json \
  --all --recent-tail 256 --max-sessions 200 \
  --max-entries-per-session 10000 \
  --max-encoded-bytes-per-session 268435456
```

For one Session, use `--session SESSION_ID` instead of `--all`. `--max-sessions` bounds the list;
the entry and byte limits bound each Session. A bounded scan reports the verified prefix and sets
`inspection_truncated` when it reaches a limit. Increase the bound deliberately and rerun to inspect
the remainder.

The audit opens independent repeatable-read, read-only transactions against both databases. It checks
the Session's History source ID, central Sampler writer SPIFFE ID, execution Identity name and UID,
executor namespace/name/UID, seal state, event cursors, and every protobuf field (including opaque
payload and unknown fields). A missing, settled, removed, corrupt, or mismatched History entry stops
the verified prefix. It rounds down at physical Sampler blocks and stops at gaps, unsupported rows,
legacy command admissions, pending HTTP-body rows, or inline diagnostic payloads. A Session with a
live owner, active turn or command, setup, recovery block, queued command, unresolved intent, live
cell/process, or pending interrupt is marked non-quiescent.

`exact_matched_encoded_bytes` is the local encoded payload size for complete physical rows whose
entries exactly match retained History. This is a candidate duplicate amount in the inspected prefix;
it is not an estimate of PostgreSQL relation, TOAST, index, WAL, or vacuum-reclaimed space. The audit
does not check durable History protection. `reclaimable_*` therefore always remains zero, even when
the exact replay comparison succeeds. The database snapshots are independent and the report can
become stale as soon as it finishes. No rows are changed.
