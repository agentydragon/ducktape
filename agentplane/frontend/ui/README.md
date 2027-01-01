# UI icons

The shared icon facade is [icons.tsx](icons.tsx). Import icons from there, not
directly from Tabler, so a glyph can be swapped or given a meaning in one place.
Tabler icons are re-exported under their Tabler names; icons drawn in this
repository are marked **ours**.

Use the meanings below and keep one action to one icon: if an action already
has an icon in one view, give it the same icon in every other view of that
action (see the Archive and Delete menu items, and the Close/Reopen Thread
action, for the pattern). When a new action needs an icon, add it to this
index with its meaning in the same change.

## Concepts

| Icon              | Meaning                                                     | Used for                                            |
| ----------------- | ----------------------------------------------------------- | --------------------------------------------------- |
| IconMessages      | Thread: an authored conversation between operator and agent | Threads tab, Back to Thread                         |
| IconLogs          | Session: the record of what ran                             | Sessions tab, Inspect Session                       |
| IconMessageCircle | A single authored message                                   | Unlinked-thread marker in authored lists            |
| IconHistory       | Historical or debug record                                  | Debug history, historical Session state, LastSeen   |
| IconArchive       | Archive                                                     | Archive a Session or Thread                         |
| IconArchiveOff    | Unarchive / reopen                                          | Unarchive a Session, reopen a closed Thread         |
| IconTrash         | Delete                                                      | Delete an Environment                               |
| IconSend          | Send a message                                              | Composer Send                                       |
| IconPlayerStop    | Interrupt the active turn                                   | Composer Interrupt                                  |
| IconPlayerPlay    | Resume                                                      | Resume a suspended Environment                      |
| IconPlayerPause   | Suspend                                                     | Suspend an Environment                              |
| IconPlayerStop    | Stop                                                        | See Interrupt above (same glyph, different surface) |

## Navigation and controls

| Icon                               | Meaning                                      |
| ---------------------------------- | -------------------------------------------- |
| IconBox                            | Environments (sidebar)                       |
| IconDatabase                       | Volumes (sidebar)                            |
| IconFingerprint                    | Identities (sidebar)                         |
| IconListCheck                      | All actions (sidebar)                        |
| IconHeartbeat                      | System status (sidebar)                      |
| IconSettings                       | Settings                                     |
| IconMenu2                          | Sidebar toggle                               |
| IconPlus                           | Create / add                                 |
| IconX                              | Close / dismiss / reject                     |
| IconCheck                          | Accept / confirmed                           |
| IconCircleCheck                    | Ready / success status mark                  |
| IconCircleX                        | Failed / gone status mark                    |
| IconClock                          | Pending status mark                          |
| IconPower                          | Stopped status mark                          |
| IconDotsVertical                   | More actions menu                            |
| IconChevronDown / IconChevronRight | Expand / collapse                            |
| IconArrowLeft                      | Back                                         |
| IconArrowRight                     | Forward / open next                          |
| IconArrowDown                      | Exported, currently unused                   |
| IconSearch                         | Search sessions                              |
| IconPencil                         | Draft / edit a message                       |
| IconAlertTriangle                  | Warning (resource pressure)                  |
| IconInfoCircle                     | Help text on hover (`info_hint.tsx`)         |
| IconKey                            | Egress credential a rule substitutes         |
| IconMemory                         | Low memory (resource pressure)               |
| IconHardDrive **ours**             | Low disk space or inodes (resource pressure) |
| IconFileText                       | Exported, currently unused                   |
| IconBug                            | Exported, currently unused                   |

## Status marks

Status marks map through [status_mark.ts](status_mark.ts) (IconPower, IconClock,
IconCircleCheck, IconCircleX above) and render through
[mark_glyph.tsx](mark_glyph.tsx) and [icon_with_badges.tsx](icon_with_badges.tsx).
Custom marks live in [custom_mark_icons.tsx](custom_mark_icons.tsx): StatusDot
(neutral placeholder) and RunningChevrons (work in progress).

## Custom and brand icons

| Icon                                                                                     | Meaning                                                                                                      |
| ---------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| SessionBox **ours**                                                                      | Session admission: open box = closed admission, closed box = open admission. Distinct from the archive tray. |
| BoldQuestionMark **ours**                                                                | Unknown / unanswered state                                                                                   |
| GmailIcon, GoogleCalendarIcon, GrafanaIcon, HeadlampIcon, LangfuseIcon (brand_icons.tsx) | The linked service itself, where a generic glyph would be ambiguous                                          |
