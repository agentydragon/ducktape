# Code Mode storage protocol

The Sampler and supervisors share tables in the Sampler's database and wake each other with `NOTIFY`, as
Sampler replicas already do for commands. Committed rows are the authority; a notification only says
which rows to re-read. Readers subscribe before their first scan, rescan after a listener reconnects
and periodically, so a missed or coalesced notification strands nothing. Neither side dials the other.

Only a running isolate lives in one process, so only its supervisor can deliver a call's result to it or
stop it. Every other operation reads or writes rows any replica can reach: starting a cell, saved values,
output, `wait` on a finished cell, and recovery after a handoff.

| Table                   | Key                                    | Written by                                                  | Holds                                                                                                                          |
| ----------------------- | -------------------------------------- | ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `code_mode_cell`        | Session, cell                          | Sampler inserts and cancels; supervisor claims and finishes | [`CellStart`](../../code_mode/cell.proto), the cell lease, the supervisor incarnation, the Sampler's read cursor, cancellation |
| `code_mode_cell_event`  | Session, cell, `seq` from 1            | Supervisor holding the cell's lease                         | `CellEvent`: output, yield, a call or the final `Finished`                                                                     |
| `code_mode_call_result` | Session, cell, `seq` of the call event | The Session's Sampler owner, once                           | [`CallResult`](../../code_mode/calls.proto)                                                                                    |
| `code_mode_catalog`     | Content digest                         | Sampler                                                     | The enabled tools, in a `json` column                                                                                          |
| `code_mode_value`       | Session, key                           | Supervisor running a cell, fenced by its lease              | A saved value, in a `json` column                                                                                              |

| Channel                   | Sent with                        | Payload       | Wakes                                                                                  |
| ------------------------- | -------------------------------- | ------------- | -------------------------------------------------------------------------------------- |
| `code_mode_cells`         | A new cell row                   | Session ID    | Supervisors with room; a per-Session supervisor follows only its own Session           |
| `code_mode_cell_activity` | Event rows                       | Session ID    | The Session's lease owner; other Sampler replicas claim the Session if it has no owner |
| `code_mode_cell_input`    | A result row or a cancel request | Session, cell | The supervisor holding the cell                                                        |

The Sampler installs the schema before any Code Mode client uses it. Application transactions
maintain the cursor and append events in sequence.
Finishing appends the final event, releases the lease, then sets `finished_at`, in one transaction.

Catalogs are keyed by the SHA-256 digest of their exact UTF-8 JSON bytes. Cells with the same enabled
tools share one copy across Sessions. The Sampler creates a missing catalog and the referencing
cell in the same transaction under the Session lease. A catalog is eligible for deletion once no
cell references it; a concurrent start must insert or lock the catalog before inserting its cell.
The foreign key prevents removal while a cell needs the catalog.

When the Sampler commits the final result to the conversation, it marks it collected in the same
transaction, clears the source and catalog reference, and deletes events and call results.
Uncollected results retain those payloads until the configured age limit or per-Session byte cap
expires them; the cap evicts oldest finished results first. Both paths keep the small cell row:
subsequent `wait` reports **already collected** or **expired**, respectively. A handle with no row
is unknown. This result cleanup does not delete cell identity rows or saved values.

`code_mode_cell_input` carries a JSON array of the Session ID and cell ID. Event notifications carry
the Session ID and coalesce per transaction; only committed changes wake a reader. The triggers do
not send process state or data to replicas. Those always come from the rows.
