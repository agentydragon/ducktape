"""Google Calendar tool definitions for the bearer-protected Google MCP server.

The standalone service in `server.py` exposes these tools at `/calendar/mcp` using the
Airlock-minted access token it reads at startup. Haku's schema exporter also builds this server
with an inert credential to validate and render stored tool calls; Haku no longer mounts it for
execution.

The tools provide shaped event reads and mutations against the Google Calendar API.
"""

from __future__ import annotations

from typing import Annotated

from fastmcp import FastMCP
from mcp.types import ToolAnnotations
from pydantic import Field

from x.google_mcp_server.google_calendar_client import (
    CalendarEvent,
    CalendarEventsPage,
    CalendarReminder,
    CalendarToolsClient,
    CreateCalendarEventArgs,
    DeleteCalendarEventArgs,
    EventDateTime,
    ListCalendarEventInstancesArgs,
    ListCalendarEventsArgs,
    UpdateCalendarEventArgs,
)
from x.google_mcp_server.google_service import build_google_api_service

# Wire-frozen server id used by caller policy and persisted tool-call rows; renaming requires
# coordinated configuration and data handling.
GOOGLE_CALENDAR_SERVER_ID = "google_calendar"
# Reads only fetch; advertise their read-only semantics to MCP clients.
_READ_ONLY = ToolAnnotations(readOnlyHint=True)


# Module-level, not local to build_mcp(): `from __future__ import annotations` makes every
# tool parameter annotation a string, resolved by pydantic against this module's globals at
# decoration time — a name only local to build_mcp() would raise NameError there.
_RemindersAnn = Annotated[
    list[CalendarReminder] | None,
    Field(default=None, description="Overrides the calendar's default reminders. Omit to use the calendar default."),
]
_AttendeesAnn = Annotated[list[str] | None, Field(default=None, description="Attendee email addresses to invite.")]
_RecurrenceAnn = Annotated[
    list[str] | None,
    Field(
        default=None,
        min_length=1,
        description="RFC 5545 RRULE content lines, one per item (for example "
        "'RRULE:FREQ=WEEKLY;BYDAY=TU,TH;COUNT=12'). DTSTART and DTEND come from start/end. "
        "COUNT includes the first occurrence. Only RRULE is currently supported.",
    ),
]
# update_event's reminders/attendees/recurrence: `None` (the default — omitted) means "leave this
# field alone"; an explicit empty list is a real value (revert reminders to the calendar default,
# clear attendees). Distinct wording from the create_event annotations above, whose `None` just
# means "no override", since create has no existing event to leave alone.
_UpdateRemindersAnn = Annotated[
    list[CalendarReminder] | None,
    Field(
        default=None,
        description="Overrides the calendar's default reminders. Omit to leave the event's existing reminders "
        "unchanged; an empty list reverts to the calendar default.",
    ),
]
_UpdateAttendeesAnn = Annotated[
    list[str] | None,
    Field(
        default=None, description="Attendee email addresses. Omit to leave the event's existing attendees unchanged."
    ),
]
_UpdateRecurrenceAnn = Annotated[
    list[str] | None,
    Field(
        default=None,
        min_length=1,
        description="RFC 5545 RRULE content lines, one per item (for example "
        "'RRULE:FREQ=WEEKLY;BYDAY=TU,TH;COUNT=12'). Omit to leave the event's existing recurrence unchanged. "
        "Only RRULE is currently supported.",
    ),
]


def build_mcp(calendar: CalendarToolsClient) -> FastMCP:
    mcp: FastMCP = FastMCP(
        name=GOOGLE_CALENDAR_SERVER_ID,
        instructions="Privileged Google Calendar tools. Reads follow haku-console's reviewed standing "
        "policy; writes require the ordinary operator-approval queue.",
    )

    @mcp.tool
    async def create_event(
        summary: Annotated[str, Field(description="Event title.")],
        start: EventDateTime,
        end: EventDateTime,
        description: Annotated[str | None, Field(default=None, description="Event body text.")] = None,
        location: str | None = None,
        calendar_id: Annotated[
            str, Field(description="Target calendar; 'primary' is the operator's main calendar.")
        ] = "primary",
        reminders: _RemindersAnn = None,
        attendees: _AttendeesAnn = None,
        recurrence: _RecurrenceAnn = None,
    ) -> CalendarEvent:
        """Create an event or recurring series, optionally with reminders and attendees."""
        args = CreateCalendarEventArgs(
            summary=summary,
            start=start,
            end=end,
            description=description,
            location=location,
            calendar_id=calendar_id,
            reminders=reminders or [],
            attendees=attendees or [],
            recurrence=recurrence,
        )
        return calendar.create_event(args)

    @mcp.tool
    async def update_event(
        event_id: Annotated[str, Field(description="Google Calendar event or recurring-series master ID to update.")],
        calendar_id: Annotated[
            str, Field(description="Calendar the event belongs to; 'primary' is the operator's main calendar.")
        ] = "primary",
        summary: Annotated[
            str | None, Field(default=None, description="Event title. Omit to leave it unchanged.")
        ] = None,
        start: Annotated[
            EventDateTime | None, Field(default=None, description="Omit to leave the existing start unchanged.")
        ] = None,
        end: Annotated[
            EventDateTime | None, Field(default=None, description="Omit to leave the existing end unchanged.")
        ] = None,
        description: Annotated[
            str | None, Field(default=None, description="Event body text. Omit to leave it unchanged.")
        ] = None,
        location: Annotated[
            str | None, Field(default=None, description="Omit to leave the existing location unchanged.")
        ] = None,
        reminders: _UpdateRemindersAnn = None,
        attendees: _UpdateAttendeesAnn = None,
        recurrence: _UpdateRecurrenceAnn = None,
    ) -> CalendarEvent:
        """Partially update an event — only the fields you set are changed; every field you leave
        unset keeps the existing event's value. Use this to rename an event, reschedule it, or
        change one field without resending the whole event."""
        args = UpdateCalendarEventArgs(
            event_id=event_id,
            calendar_id=calendar_id,
            summary=summary,
            start=start,
            end=end,
            description=description,
            location=location,
            reminders=reminders,
            attendees=attendees,
            recurrence=recurrence,
        )
        return calendar.update_event(args)

    # Keep the structured null result advertised by earlier FastMCP versions.
    @mcp.tool(
        output_schema={
            "type": "object",
            "properties": {"result": {"type": "null"}},
            "required": ["result"],
            "x-fastmcp-wrap-result": True,
        }
    )
    async def delete_event(
        event_id: Annotated[str, Field(description="Google Calendar event or recurring-series master ID to delete.")],
        calendar_id: Annotated[
            str, Field(description="Calendar the event belongs to; 'primary' is the operator's main calendar.")
        ] = "primary",
    ) -> None:
        """Delete an event or recurring series. This removes it from the calendar entirely and
        cannot be undone."""
        calendar.delete_event(DeleteCalendarEventArgs(event_id=event_id, calendar_id=calendar_id))

    @mcp.tool(annotations=_READ_ONLY)
    async def get_event(
        event_id: Annotated[str, Field(description="Google Calendar event or instance ID.")],
        calendar_id: Annotated[
            str, Field(description="Source calendar; 'primary' is the operator's main calendar.")
        ] = "primary",
    ) -> CalendarEvent:
        """Fetch one event, recurring-series master, or recurring-event instance."""
        return calendar.get_event(calendar_id, event_id)

    @mcp.tool(annotations=_READ_ONLY)
    async def list_events(
        calendar_id: Annotated[
            str, Field(description="Source calendar; 'primary' is the operator's main calendar.")
        ] = "primary",
        time_min: Annotated[
            str | None, Field(default=None, description="RFC3339 lower bound for event end time.")
        ] = None,
        time_max: Annotated[
            str | None, Field(default=None, description="RFC3339 upper bound for event start time.")
        ] = None,
        query: Annotated[str | None, Field(default=None, description="Free-text search query.")] = None,
        expand_recurring: Annotated[
            bool, Field(description="Expand recurring series into instances instead of returning series masters.")
        ] = False,
        max_results: Annotated[int, Field(ge=1, le=250, description="Maximum events per page.")] = 50,
        page_token: Annotated[
            str | None, Field(default=None, description="`next_page_token` from a previous response.")
        ] = None,
    ) -> CalendarEventsPage:
        """List events, series masters, and exceptions, optionally expanding recurring instances."""
        return calendar.list_events(
            ListCalendarEventsArgs(
                calendar_id=calendar_id,
                time_min=time_min,
                time_max=time_max,
                query=query,
                expand_recurring=expand_recurring,
                max_results=max_results,
                page_token=page_token,
            )
        )

    @mcp.tool(annotations=_READ_ONLY)
    async def list_event_instances(
        recurring_event_id: Annotated[str, Field(description="Recurring-series master event ID.")],
        calendar_id: Annotated[
            str, Field(description="Source calendar; 'primary' is the operator's main calendar.")
        ] = "primary",
        time_min: Annotated[
            str | None, Field(default=None, description="RFC3339 lower bound for instance end time.")
        ] = None,
        time_max: Annotated[
            str | None, Field(default=None, description="RFC3339 upper bound for instance start time.")
        ] = None,
        max_results: Annotated[int, Field(ge=1, le=250, description="Maximum instances per page.")] = 50,
        page_token: Annotated[
            str | None, Field(default=None, description="`next_page_token` from a previous response.")
        ] = None,
    ) -> CalendarEventsPage:
        """List the expanded occurrences and exceptions of one recurring series."""
        return calendar.list_event_instances(
            ListCalendarEventInstancesArgs(
                recurring_event_id=recurring_event_id,
                calendar_id=calendar_id,
                time_min=time_min,
                time_max=time_max,
                max_results=max_results,
                page_token=page_token,
            )
        )

    return mcp


def build_calendar_client_from_token(access_token: str | None) -> CalendarToolsClient:
    """Build the Calendar client from the server's access token or an inert schema-only credential."""
    return CalendarToolsClient(build_google_api_service("calendar", "v3", access_token))
