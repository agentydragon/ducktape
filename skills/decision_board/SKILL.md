---
name: decision_board
description: >
  Present a batch of pending go-aheads, picks and open questions to the user as
  check boxes (a batch multiple-choice question tool) or as a mobile-first
  decision board artifact they fill in with a few taps, then keep that board
  current and burn items down as answers arrive. Use when several things wait
  on the user's yes/no, choice or comment: PRs awaiting merge, approvals,
  design questions, "what needs my OK", "what could we pick up next".
---

# Decision board

When several items wait on the user, never send a prose list and never ask one
at a time. Give them one surface they can answer, at least partly, in a couple
of taps, often on a phone.

## Pick the surface

- **Check boxes in the harness.** Use them when the batch fits and the user is
  present. Claude Code's `AskUserQuestion` takes 1–4 questions with 2–4 options
  each, a header of at most 12 characters, `multiSelect`, and an automatic free
  "Other". Plain go-aheads go in one `multiSelect` question per group: ticked
  means yes, unticked means not now. That holds up to 16 items per call. An
  item that needs No, Wait or Tell me more as distinct answers, or a pick
  between options, gets its own single-select question. Put the recommendation
  first, label it `(recommended)`, and put the PR or doc link in the option
  description.
- **Board artifact.** Use it otherwise: more items than that, the user away or
  on mobile, items that need links and detail, or answers that may take hours.
  Publish a claude.ai artifact where the agent can; elsewhere use an HTML page
  wherever the user reads.
- One-question decision cards are not a batch surface. Keep them for a single
  urgent blocker, and put everything else on the board. When other agents
  already asked on their own cards, mirror those questions on the board, and
  take one off as soon as it is answered in either place.

## Items

List only what needs the user's input now: asks that are open or under
discussion. Check each item against its source right before listing it: PR
state, the owning thread or agent, the plan file. Leave out anything merged,
closed, superseded or already decided, anything an agent can settle without
them (such as a PR already set to auto-merge), and asks that only come up
later. Don't relist the user's earlier answers.

Each item has:

- **Title**: about 6 words, verb first ("Merge pool-column drop").
- **Ask**: one line saying what Yes does.
- **Recommendation**: required. Mark one answer as the default, and say why in
  one line inside the details.
- **Choices**:
  - Yes / No for a go-ahead, or 2–3 short named options for a pick.
  - Always also **Wait** (not now; it stays on the board), **Unsure** (don't
    act; the agent firms up the case) and **Tell me more** (the agent expands
    the details).
  - Plus a **Comment** button that opens a free-text box for the item. The
    box stays hidden until tapped, folds away again when left empty, and
    stays open while it holds text.
- **Links** in the first view: a PR as `#123` linking the PR, docs, the owning
  thread.
- **Flags** in the first view: irreversible, production, data deletion,
  blocks other work.
- **Details** folded in a disclosure (`<details>`): context, what each answer
  leads to, risk, what waits behind it.
- **Owner**: who acts on the answer.
- **Stable id**: a new id whenever the ask changes, so an old answer never
  applies to a new question.

Order items blocking-first, then group them by area. Within a group, put the
cheapest to answer first.

## Layout (mobile first)

At 360 px wide, the first screen shows:

- The title, `N open · M answered`, and "updated <time>" in the user's time
  zone.
- One compact card per item: the title with its links and flags, the ask, and
  one row of segmented choice buttons. Buttons are at least 44 px tall, with
  labels of 7 characters at most. The recommended button is marked but not
  pre-selected. Then the links, the owner and the Comment button; the
  comment box and the details stay closed.
- A sticky bar with "Copy answers", a save status and, where it works (see
  below), "Send to Claude".

Also:

- A tap saves at once, and a second tap clears it.
- Nothing scrolls sideways, and there are no tables.
- Both light and dark themes work.
- Answered items stay in place, visibly marked, until the agent burns them
  down.
- The board holds open asks only: no Done, history or "asked elsewhere"
  sections. Outcomes go in the chat reply.

## Saving answers and reading them back

The user must never retype an answer.

- **Store** each answer where the agent can read it. On claude.ai, declare the
  artifact `db` capability and keep one document per item,
  `answers/<item id>`, holding `{choice, note, at}`. Item definitions live in
  the page as embedded JSON, so a republish changes the board and keeps the
  answers keyed by id.
- **Notify.** Read the `wake` state in the publish result. If it says
  `armed`, add "Send to Claude": it posts a compact summary through the
  `comments` capability's `sendToClaude`, which wakes the chat that published
  the artifact. If it says `not_armed`, a comment never reaches you, so leave
  the button out. Instead ask the user to say "done" in chat, and schedule a
  re-read of the stored answers.
- **Fallback.** Where the page can't store or send (signed out, no capability,
  another host), keep answers in `localStorage` and make "Copy answers" produce
  lines like `<id>: <choice> — <note>` to paste into chat. The page says which
  mode it is in, and so does the message that delivers it.
- **Read back** the stored answers (`db_list answers`) before acting. Don't act
  on the summary alone, because notes can change after a send.

## Acting on answers

- An answer approves exactly what the item said: Yes to "merge #123" does not
  approve follow-ups.
- Route each answer to its owner with the user's pick and note verbatim. Act
  directly only on items you own.
- **Tell me more / Unsure**: expand the details, mark the item "updated", clear
  its answer so it shows as open again, and say so in one line.
- **Wait**: keep the item, sorted below the open ones, and don't re-ask in
  chat.
- **No**: take it off the board and tell its owner.
- Reply in chat with one line: what was routed, what is left, and the board
  link.

## Keep it current

- **One link.** Republish the same artifact as a new version, and never start
  a new board each round. Save the link in the project's memory or notes so
  later sessions reuse it.
- **When to republish**: an answer was routed; an item became moot (merged,
  closed, decided elsewhere); an item changed (new PR, new recommendation,
  more detail); new items arrived. Re-check every open item's source before
  each republish.
- **Burn down.** Once an answer is routed, take the item off the board and
  delete its stored answer, so the store holds only answers not yet acted on.
  Drop moot items the same way.
- When nothing is left, show "Nothing waiting on you" rather than deleting the
  board.
- In chat, point to the board and mention only what is new or urgent. Don't
  repeat the list.
