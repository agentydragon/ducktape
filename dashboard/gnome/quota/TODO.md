# TODO

See `DESIGN.md` for the UX design and rationale; this file lists deferred work.

## Rolling burn rate

The cumulative pace metric (used now) answers "will I make it to reset?". A
separate "burn rate over the last 30 minutes" metric would answer "am I
overspending right now?", which is the question worth asking before kicking
off a heavy task. Requires the extension to keep a small ring buffer of
`(timestamp, used_percent)` samples and finite-difference them. Surface as an
extra popup line: `burn (30m): 4%/h → exhausts in 5h12m at this rate`.

## Sparkline of historical pace in the popup

After the rolling history exists, show the "used % over the window so far"
history beside each row in the popup.

## Keep the same grant expanded across refreshes

The popup rebuilds when the grant count changes and reuses rows by position
when the count stays the same. Removing a neighboring grant can close the
details being read. Reordering grants can move an open disclosure to a
different grant.

Track the expanded grant by stable identity within its provider, account and
organization. Reopen it only on a unique match that still has details. Close
the disclosure if the grant disappeared or the match is ambiguous. Extend
`test_grant_disclosures_follow_individual_rows` to check which row stays open
after a removal, a reorder and a replacement with the same grant count.
