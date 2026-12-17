# Sampler journal eligibility audit

`central-sampler audit-journal` is an operator-run, read-only preview for the journal retention
proposal. It compares Sampler's completed-export checkpoint with the configured History destination,
then verifies each candidate `EventEntry` against the retained History row or packed block.

Run the command from a trusted operator shell with read-only database credentials for both services.
Sampler needs to read `sampler_journal_protection` to find the local journal floor even if no
entries have been reclaimed. The [staging diagnostic reader](../../../cluster/cdk8s/agentplane/reader_tables.py)
does not include that table.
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
executor Environment name and UID, seal state, event cursors, and every protobuf field (including opaque
payload and unknown fields). A missing, settled, removed, corrupt, or mismatched History entry stops
the verified prefix. It rounds down at physical Sampler blocks and stops at gaps, unsupported rows,
pending HTTP-body rows, or inline diagnostic payloads. A Session with a
live owner, active turn or command, setup, recovery block, queued command, unresolved intent, live
cell/process, or pending interrupt is marked non-quiescent.

`exact_matched_encoded_bytes` is the local encoded payload size for complete physical rows whose
entries exactly match retained History. This is a candidate duplicate amount in the inspected prefix;
it is not an estimate of PostgreSQL relation, TOAST, index, WAL, or vacuum-reclaimed space. The audit
does not check durable History protection. `reclaimable_*` therefore always remains zero, even when
the exact replay comparison succeeds. The database snapshots are independent and the report can
become stale as soon as it finishes. No rows are changed.

## Inventory complete physical prefixes

Use [the SQL preview](journal_reclamation_preview.sql) for a full inventory before choosing
bounds for the exact audit. Start `psql` on History with read-only credentials that also reach
`central_sampler` on the same PostgreSQL server. Supply the configured Sampler `history_target`
as `destination`.

```bash
psql -X "$HISTORY_READ_ONLY_DSN" \
  -v destination="$SAMPLER_HISTORY_TARGET" -v recent_tail=256 \
  -f agentplane/sampler/docs/journal_reclamation_preview.sql
```

The preview uses read-only snapshots and emits aggregate counts and bytes. Each stage counts
complete standalone rows and APB blocks through all prior bounds. The local coverage stage
requires a gap-free, nonoverlapping journal from cursor 1 through the logical tail. The later
bounds account for the recent tail, the completed checkpoint, the matching History source and
cursor, History settlement and removal, pending Sampler HTTP bodies, and local work. The
quiescence counts can overlap. A block that crosses a bound stays local in its entirety.

The quiescent stage is a metadata upper bound. The bounded exact audit above checks the
History writer, executor and execution Identity binding, seal state, exact retained entries
and inline diagnostics. The final SQL stage applies the observed History protection cursor.
A positive value there still requires a valid Sampler proof bound to that History store and
Session, the remaining retention rollout gates, and rechecks under lock. The SQL invocation
does not request protection. The two snapshots have independent replay positions.

Encoded bytes are the summed lengths of the Sampler row and block payloads. The relation
sizes include heap, TOAST and indexes. A deletion's effect on allocated space and WAL would
need a separate canary.

### December 14 staging preview

At December 14, 20:50 Pacific time (December 15, 04:50 UTC), the replica reported 133
Sampler Sessions with complete local coverage. The 256-entry tail reserved 32,621 logical
entries, which held back 39,866 once crossing blocks were included. Completed export lag
within the candidate range was zero.

| Cumulative bound                       | Sessions |    Entries | Standalone rows |    Blocks |  Encoded bytes |
| -------------------------------------- | -------: | ---------: | --------------: | --------: | -------------: |
| All local records                      |      133 | 79,931,960 |           5,293 | 1,211,944 | 32,070,189,883 |
| 256-entry tail and completed export    |      124 | 79,892,094 |           3,136 | 1,211,216 | 32,056,863,269 |
| History source, cursor and loss bounds |      123 | 79,891,415 |           3,136 | 1,211,202 | 32,056,528,293 |
| No pending body in the prefix          |      123 | 79,891,415 |           3,136 | 1,211,202 | 32,056,528,293 |
| Quiescent Sessions                     |      120 | 71,181,063 |           3,030 | 1,074,823 | 28,084,488,752 |
| Observed History protection            |        0 |          0 |               0 |         0 |              0 |

One Session lacked a matching History source. Its prefix accounted for 679 entries in 14
blocks. No matching History settlement or removal intersected the export range. Both pending
Sampler body rows were outside the candidate prefixes. Five Sessions were non-quiescent,
three with candidate prefixes. Across those five Sessions, three had recovery blocks, two
had unresolved intents, and two had active turns and commands. These conditions can coexist.

The 256-entry tail leaves a metadata ceiling of 26.16 GiB of local encoded journal payload.
The Sampler event and block relations occupied 35.33 GiB. A separate 4,096-entry run about a
minute earlier found a 26.00 GiB ceiling across 117 Sessions with 70,727,908 entries in 2,167
standalone rows and 1,068,077 blocks.

The maximum observed History protection cursor was zero for both runs. The replica reader
could not inspect Sampler's persisted proof rows or the History store ID. Readable History
protection alone excludes every prefix on these snapshots, so zero rows and zero bytes have
a reclamation proof.

A bounded exact audit ending at 20:51 Pacific scanned all 133 Sessions with limits of 256
entries and 4 MiB of encoded data per Session. It found 5,277 exact entries in 44 complete
blocks across 27 Sessions, totaling 294,981 encoded bytes. Of these, 26 quiescent Sessions
accounted for 5,149 entries in 43 blocks, or 288,288 encoded bytes.

| Reported audit stop       | Sessions |
| ------------------------- | -------: |
| Inline diagnostic payload |       62 |
| Retained entry mismatch   |       46 |
| Inspection budget         |       15 |
| Recent tail               |        9 |
| History binding mismatch  |        1 |

The first reported inline diagnostic or entry mismatch was between cursor 10 and 237.
The audit encountered zero missing, settled or explicitly removed entries before its other
stops. The 15 budget stops leave those prefixes partially inspected. These bounds and stops
keep the exact match total from being a full estimate of the retained duplicates.

### December 15 staging follow-up (UTC)

At 05:13 UTC a read-only variant of the SQL preview evaluated four tail sizes in one
query, using the same pair of replica snapshots for all four. Each row counts complete
physical records through the quiescent stage. The observed History protection bound
reduced every row to **zero bytes**.

| Tail entries | Sessions | Candidate entries | Standalone rows |  Blocks |  Encoded bytes |
| -----------: | -------: | ----------------: | --------------: | ------: | -------------: |
|          256 |      118 |        64,824,540 |           2,970 | 969,208 | 24,903,039,616 |
|        1,024 |      117 |        64,734,194 |           2,667 | 967,863 | 24,871,246,537 |
|        4,096 |      115 |        64,379,230 |           2,107 | 962,554 | 24,738,129,206 |
|       16,384 |      111 |        62,998,407 |           1,003 | 941,547 | 24,202,163,476 |

A separate replica comparison examined complete Sampler records ending within the first
256 cursors of each Session. Of 133 Sessions, 132 matched the current writer and source.
The remaining source matched a [former writer](../../httpbody/maintenance/README.md#clean-up-a-former-sampler-serviceaccount).
This comparison counted entries across the sample, including entries past the first audit
stop. The earlier audit counted Sessions by first stop.

Of 27,567 compared entries, 26,709 matched byte for byte. In all 858 differences, History
retained an inline provider response and Sampler stored its SHA-256 digest. Hashing each
original fragment reproduced the digest, and the other fields agreed. History held another
1,140 fragments inline that also remained inline in Sampler. Of those 1,998 History bodies,
1,312 were past seven days and 686 were still within the retention window at inspection.
Keep exact equality for protection: matching a digest to an inline body only explains the
difference.

#### Candidate for the first protected prefix

A full comparison of one idle, unsealed Session found matching writer, source, execution
Identity and executor. Sampler, the completed checkpoint and History agreed at cursor 6,388.
There were no pending Sampler bodies. Of 6,388 entries, 5,414 matched exactly and the other
974 differed only in body representation. At 05:48 UTC the deployed History cleanup dry run
found all 974 eligible in 88 blocks with no skips. It did not rewrite them.

The first difference at cursor 57 blocked the first local block. With a 4,096-entry tail,
up to 2,292 entries could qualify after cleanup and a fresh exact audit. The observed
protection cursor was zero. Recheck eligibility before issuing any proof.
