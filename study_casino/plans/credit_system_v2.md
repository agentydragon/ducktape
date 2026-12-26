# Credit milestones and breaks

Extend [live-session awards](../credit_award.py), [tunables](../credit_constants.py)
and per-user [`CreditStateRow`](../models.py). Ship in this order.

## 1. Hourly milestones

- Track accumulated study and earned-break seconds and which hours have paid.
  Pauses preserve continuity. Carry progress into sessions resumed during
  an earned break.
- At `session.complete`, pay each newly completed hour once. Hour `h`
  earns `min(5 × h, 20)` credits times the streak multiplier.
- Test exact boundaries, partial hours, retries and carry-forward.
  A 2½-hour session earns 15 before the multiplier. Hour five still earns 20.

## 2. Earned breaks

- Accrue one break minute per three minutes studied. Define and test rounding.
  Record start time, accrued duration, settled credits and starting multiplier.
- Settle elapsed time on server requests at one credit per break minute
  times the captured multiplier. Test repeated requests, natural expiry and
  early study restart. Settle only elapsed time and discard unused time.
- Specify when to pay a milestone crossed during a break if no new session
  completes. Check settlement and session completion cannot both pay it.

## 3. UI

Use server values for the active milestone countdown and bonus, break time
remaining and earning rate, and milestone and break totals in stats.
Allow skipping straight to study. Verify [wire models and changelog](../AGENTS.md)
as each feature ships.
