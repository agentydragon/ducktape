import { SUBJECTS } from "./theme.js";

// Project the daily-bonus state of the current moment. All rules and amounts
// are server-derived (`credit_state`); the only client-side math is comparing
// the local active-session timer against the server-provided threshold.
// `bonusPercent` is the streak bonus a session saved right now would earn —
// the post-qualification percent once today's threshold is crossed.
export function projectDailyBonus(creditState, activeSession, activeElapsedSec) {
  const elapsed = activeSession ? activeElapsedSec : 0;
  const remainingSec = Math.max(
    0,
    creditState.daily_bonus_threshold_seconds - creditState.today_study_seconds - elapsed
  );
  const unlocked = !creditState.daily_bonus_claimed_today && remainingSec <= 0;
  return {
    remainingSec,
    unlocked,
    bonusPercent: unlocked ? creditState.pending_bonus_percent : creditState.streak_bonus_percent,
  };
}

// Estimated credits a session saved right now would earn (base + unlocked
// daily bonus, at the projected multiplier). Server settles the real award.
export function projectSessionCredits(creditState, activeSession, activeElapsedSec) {
  const { unlocked, bonusPercent } = projectDailyBonus(creditState, activeSession, activeElapsedSec);
  const bonus = unlocked ? creditState.daily_bonus_credits : 0;
  return { estimate: (activeElapsedSec / 60 + bonus) * (1 + bonusPercent / 100), includesBonus: unlocked };
}

export function getElapsedSec(session, now = Date.now()) {
  if (!session) return 0;
  let ms = now - session.startTime - (session.pausedDuration || 0);
  if (session.paused && session.pauseStartedAt) ms -= now - session.pauseStartedAt;
  return Math.max(0, ms / 1000);
}

// Server returns server-shaped session fields (id, subject, seconds,
// ended_at_ms); the JSX layer uses camelCase (endedAt). Shared by
// use_casino.js (own sessions) and StatsView's admin cross-user picker.
export function mapSessionRead(row) {
  return {
    id: row.id,
    subject: row.subject,
    seconds: Math.floor(row.seconds ?? 0),
    endedAt: Math.floor(row.ended_at_ms ?? 0),
  };
}

export function bucketBySubject(sessions) {
  const bySubject = {};
  SUBJECTS.forEach((s) => (bySubject[s] = 0));
  sessions.forEach((s) => {
    bySubject[s.subject] = (bySubject[s.subject] || 0) + s.seconds;
  });
  return bySubject;
}

const DAY_MS = 24 * 60 * 60 * 1000;
const WEEK_MS = 7 * DAY_MS;
const DAILY_BUCKET_COUNT = 30;
const WEEKLY_BUCKET_COUNT = 12;

function startOfLocalDay(ms) {
  const d = new Date(ms);
  d.setHours(0, 0, 0, 0);
  return d.getTime();
}

function startOfLocalWeek(ms) {
  const d = new Date(startOfLocalDay(ms));
  d.setDate(d.getDate() - ((d.getDay() + 6) % 7)); // back to Monday
  return d.getTime();
}

const BUCKET_DATE_FMT = new Intl.DateTimeFormat([], { month: "short", day: "numeric" });

/** Aggregate sessions into fixed-width trailing time buckets ("day" or
 *  "week", in the browser's local timezone) for the study-time graph. */
export function bucketStudyTime(sessions, granularity) {
  const daily = granularity === "day";
  const count = daily ? DAILY_BUCKET_COUNT : WEEKLY_BUCKET_COUNT;
  const step = daily ? DAY_MS : WEEK_MS;
  const latestStart = daily ? startOfLocalDay(Date.now()) : startOfLocalWeek(Date.now());

  const buckets = Array.from({ length: count }, (_, i) => ({
    start: latestStart - (count - 1 - i) * step,
    seconds: 0,
  }));
  const indexByStart = new Map(buckets.map((b, i) => [b.start, i]));

  sessions.forEach((s) => {
    const start = daily ? startOfLocalDay(s.endedAt) : startOfLocalWeek(s.endedAt);
    const idx = indexByStart.get(start);
    if (idx !== undefined) buckets[idx].seconds += s.seconds;
  });

  return buckets.map((b) => ({
    key: b.start,
    label: daily
      ? BUCKET_DATE_FMT.format(b.start)
      : `${BUCKET_DATE_FMT.format(b.start)}–${BUCKET_DATE_FMT.format(b.start + 6 * DAY_MS)}`,
    seconds: b.seconds,
  }));
}
