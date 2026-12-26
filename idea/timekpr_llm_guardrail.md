# LLM-mediated time limits

A rigid Timekpr lockout can interrupt necessary work and encourage disabling
the service permanently. Try a short, supportive intervention that interrupts
distraction while preserving a bounded way back to work.

## First experiment

Prototype a local daemon that enters restricted desktop mode, opens a kiosk
browser and accepts a local unlock. Test whether that loop helps before
adding an LLM.

Then try a memory-aware chat (e.g. Claude.ai) with durable instructions.
Ask what the user needs, recall their goals, distinguish deliberate work
from avoidance and agree on a bounded next action. Give the assistant an
explicit tool to grant a temporary extension when appropriate.

## Decisions

- Scope the grant to five minutes, one app, allowed URLs or temporary full access.
- Compare a local agent reachable over Nebula, a cluster relay and short-lived
  signed grants consumed locally. Consider an authenticated MCP interface.
- Decide what belongs in provider memory, what stays local and whether to
  record reasons for review.
- Define offline and provider-outage behavior. Decide how to handle
  `sudo systemctl stop` without encouraging permanent removal.
