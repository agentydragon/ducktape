# Code Mode supervisor

The supervisor schedules cells from the [Code Mode tables](code_mode_storage.md). A replica
subscribes to PostgreSQL before scanning for work and rescans on notifications, reconnects, and a
required periodic interval. It claims only while it has an available local worker slot. The
per-Session limit is shared across replicas: each claim locks the Session's claim namespace,
recounts live cells, and locks the next pending cell. Expiration never makes a claimed cell
eligible for replay.

The supervisor starts a worker with only its cell's inputs and a private callback interface. That
interface cannot name a different Session or cell when writing events, reading a call result, or
using saved values. Each save checks the Session limits and commits in its own transaction, fenced
by the cell's live lease. Loads return the last committed JSON, distinguishing a missing key from
JSON null. Concurrent saves serialize; a load followed by a save is not an atomic update.

The supervisor renews leases while workers run. A lost lease ends the supervisor's work on the
cell; the Session's owner settles it. The normal finish commits the final event and releases the
lease together. When draining, the supervisor stops taking new claims and gives active workers the
configured grace to finish. At the deadline it cancels pending worker requests and asks remaining
workers to stop. A worker that does not stop within its cancellation budget is killed and recorded
as lost.

The supervisor limit message has no defaults. Startup, renewal, and the associated database
operations must all fit within the lease. The supervisor refuses cell starts whose limits exceed
its configured ceilings. The worker implementation, Sampler integration and staging allocation
are covered in the [implementation plan](../plans/code_mode_isolates.md).
