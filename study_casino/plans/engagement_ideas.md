# Study engagement ideas

After [milestones and breaks](credit_system_v2.md), evaluate in priority order.
Keep earned rest days and the one-way [credit economy](../README.md).
Never let users wager winnings or lose balances for missing study.

1. **Daily study gate.** Compare a free spin after 25 minutes, a per-bet
   credit cap equal to today’s study minutes and a minimum study threshold
   with remaining minutes shown while locked.
2. **Session bonus.** Evaluate a surprise multiplier (e.g. 15% chance of
   double credits) or rare cosmetic drop. Resolve on the server and record
   both [RNG audit tables](../models.py) for replay.
3. **Weekly challenges.** Rotate subject balance (three Anatomy sessions),
   focus (one two-hour block) and timing (two starts before 10 AM).
   Budget bonus credits and plan schema and UI work.
4. **Jackpot.** Consider pooling part of losing wagers for a Sunday draw,
   with eligibility earned through study milestones (one ticket per hour).
   Check schema, UI and economic effects first.

## Independent UI ideas

- One-tap last subject and a five-minute start tied to
  [`DAILY_FIRST_BONUS`](../credit_constants.py).
- Show prize progress and estimated study days at current pace. Add next
  streak milestone and rest-day progress.
- Unlock card backs, felt, slot themes or titles through lifetime study
  hours or streaks only. Keep cosmetics outside token purchases.
