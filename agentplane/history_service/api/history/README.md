# Retained History read contract

[`history_service.proto`](history_service.proto) defines the authenticated read API. Consumers
read runner-authored `EventEntry` values; physical PostgreSQL rows are not the interface.

History can losslessly compact native frames, streamed deltas, BoundaryRecord and ExecutionProgress
events. The writer stores bounded APB v1 zstd blocks and a cursor/kind/size index, then
reconstructs entries at the read boundary. This is internal storage, not a new event type.

Correctness requirements:

- Packing preserves each entry's cursor, origin, timestamp, source references, protobuf values
  and unknown fields. A native frame's `line` string stays byte-for-byte equal. An interrupted,
  failed or never-completed item needs no future completion to remain readable.
- `ReadSessionEvents` and `FollowSession` return the same ordered entries and watermarks whether
  the requested cursor lies inside a block, in an unpacked tail, or between storage forms.
  Kind filtering and `StartBack` count logical entries. Follow's event/byte limits apply to the
  reconstructed response; an oversized entry is still returned alone.
- Observation pagination and native/evidence lookups retain their original cursor identities.
  The fold consumes exactly the same events. Batched sequence reads decompress a selected block
  once and do not issue one database query per requested source sequence.
- An ingress retry at a packed cursor is checked against the original event. Equal retries are
  idempotent; changed events conflict. Packing does not turn these cursors into settled gaps.
- Packing, singleton deletion and the ingress acknowledgement watermark commit atomically under
  the Session writer lock. Readers use one snapshot for indexes, bodies, watermarks and existing
  settlement/removal records. Corrupt or missing block content fails the read.
- Existing completion-based settlement remains independent and may remove proven redundant
  pairs from either storage form. Only settlement/removal records authorize missing cursors.

Central Sampler `provider_wire` / `received` boundaries may store `payload` separately from their
immutable `EventEntry`. The entry retains `http_body_sha256`, computed over that fragment's exact
bytes. New `application/octet-stream` records carry the HTTP read directly. For older
`application/json` records, reassemble the fragments before decoding the JSON wrapper.
Authorized `ReadSessionEvents`, `FollowSession`, and sequence reads rehydrate the bytes while
the current retention window includes the capture time. After expiry they return an empty payload and
the digest still present. A bounded cleanup worker deletes only expired body rows. Replaying an
inline event against its hash reference is equivalent only for the authenticated central Sampler
writer, and a replay never restores an expired or previously released body. Other boundary kinds
and runner-authored events keep their existing representation.

Follow budgets a detached fragment by its original payload size, even when it compresses
to a few bytes in storage. This keeps the response bound independent of the storage codec.

History writes use `ingress.event_block_writes` and the APB v1 zstd profile. Every concrete event kind may be packed once the writer is enabled; readers always decode the same versioned block format. The setting affects new writes only and does not rewrite existing Sessions. Disabling it leaves existing APB blocks readable and stores later eligible entries as ordinary rows.

APB blocks contain at most 256 entries and 8 MiB of decoded event bodies. Larger
individual frames remain ordinary entries. A block is never extended with an accumulated prefix;
only explicit settlement can prune an existing block. This bounds decompression and rewrite work.
Only eligible entries written with the flag enabled enter the packer's partial index. Old history
and oversized frames cannot cause repeated scans of a growing unpacked prefix.
