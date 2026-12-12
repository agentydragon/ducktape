# Central sampler metrics

The sampler exports cumulative OTLP metrics every 10 seconds through Alloy.
Use rates over several minutes for histograms and counters. Sum backlog counts
across replicas and take the maximum age. Series identify service instances.
They carry no session, request, or model identifiers.

## Provider streams

These instruments cover Responses, Chat Completions and Anthropic Messages
streams with evidence recording enabled.
The names below use Prometheus unit and counter suffixes.

- For Responses only, `sampler_provider_generation_seconds` measures the difference between
  completed_at and created_at. `sampler_provider_completion_lag_seconds` measures
  wall time from completed_at until the sampler parses response.completed.
  Missing or invalid timestamp pairs are omitted. Clock skew and timestamp
  precision affect lag. Negative lag samples are omitted.
- `sampler_pending_provider_events` and `sampler_oldest_unpersisted_event_age_seconds`
  cover complete data-bearing SSE frames already read from the response body
  through successful evidence persistence. Pending frames disappear when a stream
  exits, including on failure. Partial frames and unread network data are invisible.
- `sampler_provider_events_total` counts stages received, parsed and persisted.
  A failed stream can leave a permanent difference between cumulative counts.
- `sampler_wire_to_projection_seconds` runs from the read containing the final SSE
  delimiter to commit of the event and its observations. Only events with
  observations contribute. This includes earlier work from the same read.

## Storage and dispatch

- `sampler_evidence_transaction_seconds` covers provider evidence writes across
  protocols, including HTTP headers and wire reads, by outcome (ok or error).
  `sampler_evidence_batch_size` counts provider payloads per successful transaction.
  Headers and raw transport reads still commit separately before parsing.
- `sampler_evidence_phase_seconds` splits writes by phase. begin_and_name includes
  pool acquisition, BEGIN and transaction naming. owner_lock includes the header
  query. attempt_and_session combines the DB-clock lease check and optional renewal
  with the narrow session-state lock/read. append includes journal writes and
  observation handling. commit includes
  transaction teardown. journal_seal measures individual sealing attempts across
  **all** journal writes and overlaps append. Do not sum these histograms.
- `sampler_sampling_result_to_cell_dispatch_seconds` and
  `sampler_cell_result_to_sampling_dispatch_seconds` pair adjacent result and
  dispatch boundaries within a driver turn. Timestamps are taken at journal
  recording, and only committed transactions contribute. Handoffs reset pairing.

For an incident, compare the p95 completion lag with the p95 generation time.
If lag rises, check wire-to-projection and the storage phases. A high completion
lag alone can include network buffering. For a single thread, use the
[journal matching procedure](stream_latency.md) to correlate exact attempts.

## Tuning buffered writes

Set these optional central sampler fields in the environment's `central_sampler`
configuration. Omitting them leaves the defaults in the sampler binary.

| Setting                      | Default |      Range | Effect                                                                 |
| ---------------------------- | ------: | ---------: | ---------------------------------------------------------------------- |
| `provider_batch_events`      |     128 |     1–4096 | Maximum parsed events per transaction. Set 1 for single-event commits. |
| `provider_read_buffer_bytes` |   32768 | 16–1048576 | Size of the SSE reader buffer in bytes.                                |

The reader flushes before another read, on a terminal frame or on failure.
It never waits to fill a batch. One event can span multiple reads, so the
buffer size does not cap the size of an individual event. The existing 64 MiB
provider stream limit still applies. The journal may split bulk inserts to
fit the block packer's lookback within the same transaction.
