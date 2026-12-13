// Package actions owns Action commands, receipt waiting/recovery and domain
// formatting. Command takes invocation services and returns a Cobra subtree;
// commands consume arguments/files and produce the existing receipts, results,
// text or JSON and typed outcomes. Submission occurs once; callers reconcile an uncertain response by the same key. Read/watch
// retries, terminal exit codes, cancellation, flags and credentials are preserved.
// Signal handling, streams, global deadlines and envelopes stay in invocation.
package actions
