# Plaid TODO

## Cross-ID mapping after relinking

The Link service can delete local data for a detached account after a preview and revalidation
check. Plaid may return different account IDs after relinking or account changes; the inventory
does not infer that two IDs represent the same real-world account or map history between them.

## Dated earmarks in Net Worth

Represent a reserved amount in the reporting currency over an explicit effective interval.
Specify when the reserve begins and when it is released. Allow an open end for an active
earmark and use successive intervals when the amount changes.

Evaluate the active earmarks on each balance date. Show linked net worth, the amount
earmarked on that date, and the amount available for spending. Account for any corresponding
recorded liability once when calculating available funds. Add tests for the start, release,
and partial-release dates, including payment of a liability that has already been recorded.

## Reconstruct missing Net Worth balances

For a deposit or credit account with complete posted transaction coverage, replay the
ledger from a compatible observed or statement balance. Use mapped account sources across
a relink and reconcile the result against the next available balance. Check balance
semantics and transaction timing, including pending authorizations, payments, and transfers.

Label reconstructed points and their provenance in Net Worth. Preserve observed points
and leave gaps where the ledger and anchors fail to reconcile. Historical investment
values require dated prices or provider valuations in addition to transaction history.

## Recoverable whole-Item removal

`/api/links/{item_id}/remove` removes the remote Item, deletes its access-token Secret, then purges
mirrored rows. A crash after Secret deletion leaves the local Item without a token to retry; a lost
`/item/remove` response also leaves remote progress uncertain. Track each explicit removal durably
across these steps and define how to reconcile an ambiguous Plaid response without assuming repeated
`/item/remove` calls are idempotent. Preserve the user's whole-Item removal scope and retain the
append-only `sync_runs`, `plaid_api_events`, and webhook audit rows.
