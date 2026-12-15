# Known limit of premise P1

The remaining [case](cases.mjs) checks the legacy `RegExp.$1` state that
`exec` writes. Reading it before the match changes Node’s output. The
analysis needs to account for writes to the legacy statics by pattern
operations and reads of the corresponding properties.

Run `bbr test //devinfra/js/debundle/lean/effects:effects_known_gaps_test`.
A refusal means the limit is gone: promote the case to the
[ordinary regressions](../../cases.mjs). That suite already covers computed
and copied mutators, spread forwarding, direct aliases in skipped code and
global binding definitions.
