import { expect } from "playwright/test";
import { visual, mobile } from "../../../../testing/frontend_visual/visual_page";
import { presentations, mountExample } from "./presentation_cases";

presentations("google_calendar", [
  {
    name: "create_event",
    arguments: {
      summary: "Facilities coordination",
      calendar_id: "facilities@example.test",
      start: { date_time: "2026-11-23T09:00:00-08:00", time_zone: "America/Los_Angeles" },
      end: { date_time: "2026-11-23T09:30:00-08:00", time_zone: "America/Los_Angeles" },
      location: "Meeting room 2",
      attendees: ["coordinator@example.test"],
      reminders: [{ method: "email", minutes_before_start: 15 }],
      recurrence: ["RRULE:FREQ=WEEKLY;COUNT=4"],
    },
    result: {
      event_id: "facilities-series",
      summary: "Facilities coordination",
      html_link: "https://calendar.google.com/calendar/event?eid=facilities-series",
      status: "confirmed",
      start: { date_time: "2026-11-23T09:00:00-08:00", time_zone: "America/Los_Angeles" },
      end: { date_time: "2026-11-23T09:30:00-08:00", time_zone: "America/Los_Angeles" },
      location: "Meeting room 2",
      recurrence: ["RRULE:FREQ=WEEKLY;COUNT=4"],
      attendees: [
        { email: "coordinator@example.test", display_name: "Facilities coordinator", response_status: "accepted" },
      ],
    },
    resultText: "Facilities coordination",
    livePreview: [
      "google-calendar-event-preview",
      { calendar: { calendarId: "facilities@example.test", summary: "Facilities calendar" } },
      "Facilities calendar",
    ],
  },
  {
    name: "update_event",
    arguments: {
      event_id: "facilities-series",
      calendar_id: "facilities@example.test",
      summary: "Facilities coordination (rescheduled)",
      location: "",
      attendees: [],
      reminders: [],
    },
    result: {
      event_id: "facilities-series",
      summary: "Facilities coordination (rescheduled)",
      html_link: "https://calendar.google.com/calendar/event?eid=facilities-series",
      status: "confirmed",
      start: { date_time: "2026-11-23T09:00:00-08:00", time_zone: "America/Los_Angeles" },
      end: { date_time: "2026-11-23T09:30:00-08:00", time_zone: "America/Los_Angeles" },
      location: null,
      recurrence: ["RRULE:FREQ=WEEKLY;COUNT=4"],
      attendees: [],
    },
    resultText: "Facilities coordination (rescheduled)",
    livePreview: [
      "google-calendar-event-preview",
      {
        calendar: { calendarId: "facilities@example.test", summary: "Facilities calendar" },
        event: {
          eventId: "facilities-series",
          summary: "Facilities coordination",
          htmlLink: "https://calendar.google.com/calendar/event?eid=facilities-series",
          start: { dateTime: "2026-11-23T09:00:00-08:00", timeZone: "America/Los_Angeles" },
          end: { dateTime: "2026-11-23T09:30:00-08:00", timeZone: "America/Los_Angeles" },
          scope: "GOOGLE_CALENDAR_EVENT_SCOPE_SERIES",
        },
      },
      "Facilities calendar",
    ],
  },
  {
    name: "delete_event",
    arguments: { event_id: "facilities-series_20261130T170000Z", calendar_id: "facilities@example.test" },
    result: null,
    resultText: "Deletion confirmed.",
    livePreview: [
      "google-calendar-event-preview",
      {
        calendar: { calendarId: "facilities@example.test", summary: "Facilities calendar" },
        event: {
          eventId: "facilities-series_20261130T170000Z",
          summary: "Facilities coordination",
          htmlLink: "https://calendar.google.com/calendar/event?eid=facilities-series_20261130T170000Z",
          start: { dateTime: "2026-11-30T09:00:00-08:00", timeZone: "America/Los_Angeles" },
          end: { dateTime: "2026-11-30T09:30:00-08:00", timeZone: "America/Los_Angeles" },
          scope: "GOOGLE_CALENDAR_EVENT_SCOPE_OCCURRENCE",
        },
      },
      "Facilities calendar",
    ],
  },
  {
    name: "get_event",
    arguments: { event_id: "office-closure", calendar_id: "facilities@example.test" },
    result: {
      event_id: "office-closure",
      summary: "Office closure",
      html_link: "https://calendar.google.com/calendar/event?eid=office-closure",
      start: { date: "2026-11-26" },
      end: { date: "2026-11-28" },
    },
    resultText: "All day",
    livePreview: [
      "google-calendar-event-preview",
      {
        calendar: { calendarId: "facilities@example.test", summary: "Facilities calendar" },
        event: {
          eventId: "office-closure",
          summary: "Office closure",
          htmlLink: "https://calendar.google.com/calendar/event?eid=office-closure",
          start: { date: "2026-11-26" },
          end: { date: "2026-11-28" },
          scope: "GOOGLE_CALENDAR_EVENT_SCOPE_SINGLE_EVENT",
        },
      },
      "Facilities calendar",
    ],
  },
  {
    name: "list_events",
    arguments: {
      calendar_id: "facilities@example.test",
      time_min: "2026-11-23T00:00:00-08:00",
      time_max: "2026-12-01T00:00:00-08:00",
      query: "facilities",
    },
    result: {
      events: [
        {
          event_id: "facilities-series",
          summary: "Facilities coordination",
          html_link: "https://calendar.google.com/calendar/event?eid=facilities-series",
          status: "confirmed",
          start: { date_time: "2026-11-23T09:00:00-08:00", time_zone: "America/Los_Angeles" },
          end: { date_time: "2026-11-23T09:30:00-08:00", time_zone: "America/Los_Angeles" },
          location: "Meeting room 2",
          recurrence: ["RRULE:FREQ=WEEKLY;COUNT=4"],
          attendees: [
            { email: "coordinator@example.test", display_name: "Facilities coordinator", response_status: "accepted" },
          ],
        },
        {
          event_id: "office-closure",
          summary: "Office closure",
          html_link: "https://calendar.google.com/calendar/event?eid=office-closure",
          start: { date: "2026-11-26" },
          end: { date: "2026-11-28" },
        },
      ],
      summary: "Facilities schedule",
      next_page_token: "next-page",
    },
    resultText: "More events are available.",
    livePreview: [
      "google-calendar-event-preview",
      { calendar: { calendarId: "facilities@example.test", summary: "Facilities calendar" } },
      "Facilities calendar",
    ],
  },
  {
    name: "list_event_instances",
    arguments: {
      calendar_id: "facilities@example.test",
      recurring_event_id: "facilities-series",
      time_min: "2026-11-23T00:00:00-08:00",
      time_max: "2026-12-01T00:00:00-08:00",
    },
    result: {
      events: [
        {
          event_id: "facilities-series_20261123T170000Z",
          summary: "Facilities coordination",
          html_link: "https://calendar.google.com/calendar/event?eid=facilities-series_20261123T170000Z",
          status: "confirmed",
          start: { date_time: "2026-11-23T09:00:00-08:00", time_zone: "America/Los_Angeles" },
          end: { date_time: "2026-11-23T09:30:00-08:00", time_zone: "America/Los_Angeles" },
          location: "Meeting room 2",
          recurrence: [],
          attendees: [
            { email: "coordinator@example.test", display_name: "Facilities coordinator", response_status: "accepted" },
          ],
          recurring_event_id: "facilities-series",
        },
        {
          event_id: "facilities-series_20261130T170000Z",
          status: "cancelled",
          recurring_event_id: "facilities-series",
          original_start_time: { date_time: "2026-11-30T09:00:00-08:00", time_zone: "America/Los_Angeles" },
        },
      ],
    },
    resultText: "Cancelled",
    livePreview: [
      "google-calendar-event-preview",
      {
        calendar: { calendarId: "facilities@example.test", summary: "Facilities calendar" },
        event: {
          eventId: "facilities-series",
          summary: "Facilities coordination",
          htmlLink: "https://calendar.google.com/calendar/event?eid=facilities-series",
          start: { dateTime: "2026-11-23T09:00:00-08:00", timeZone: "America/Los_Angeles" },
          end: { dateTime: "2026-11-23T09:30:00-08:00", timeZone: "America/Los_Angeles" },
          scope: "GOOGLE_CALENDAR_EVENT_SCOPE_SERIES",
        },
      },
      "Facilities calendar",
    ],
  },
]);

visual("test_calendar_source_time_touch", { ...mobile, hasTouch: true }, async (page, capture, viewport) => {
  const args = {
    summary: "Facilities coordination",
    start: { date_time: "2026-11-23T09:00:00-08:00", time_zone: "America/Los_Angeles" },
    end: { date_time: "2026-11-23T09:30:00-08:00", time_zone: "America/Los_Angeles" },
    calendar_id: "facilities@example.test",
  };
  await mountExample(
    page,
    viewport.width,
    "google_calendar",
    "create_event",
    args,
    {
      content: [
        {
          type: "text",
          text: JSON.stringify({
            event_id: "facilities-series",
            summary: "Facilities coordination",
            html_link: "https://calendar.google.com/calendar/event?eid=facilities-series",
            status: "confirmed",
            start: { date_time: "2026-11-23T09:00:00-08:00", time_zone: "America/Los_Angeles" },
            end: { date_time: "2026-11-23T09:30:00-08:00", time_zone: "America/Los_Angeles" },
            location: "Meeting room 2",
            recurrence: ["RRULE:FREQ=WEEKLY;COUNT=4"],
            attendees: [
              {
                email: "coordinator@example.test",
                display_name: "Facilities coordinator",
                response_status: "accepted",
              },
            ],
          }),
        },
      ],
      structuredContent: {
        event_id: "facilities-series",
        summary: "Facilities coordination",
        html_link: "https://calendar.google.com/calendar/event?eid=facilities-series",
        status: "confirmed",
        start: { date_time: "2026-11-23T09:00:00-08:00", time_zone: "America/Los_Angeles" },
        end: { date_time: "2026-11-23T09:30:00-08:00", time_zone: "America/Los_Angeles" },
        location: "Meeting room 2",
        recurrence: ["RRULE:FREQ=WEEKLY;COUNT=4"],
        attendees: [
          { email: "coordinator@example.test", display_name: "Facilities coordinator", response_status: "accepted" },
        ],
      },
    },
    {
      "google-calendar-event-preview": {
        calendar: { calendarId: "facilities@example.test", summary: "Facilities calendar" },
      },
    }
  );
  const sidebar = page.locator("[data-action-visual=sidebar]");
  const when = sidebar.getByRole("button", { name: "Mon, Nov 23, 2026 · 5:00 PM – 5:30 PM", exact: true });
  await when.tap();
  const tooltip = page.getByRole("tooltip");
  await expect(tooltip).toContainText("2026-11-23T09:00:00-08:00 · America/Los_Angeles");
  await expect(sidebar.getByRole("button", { name: "Expand ", exact: false })).toHaveAttribute(
    "aria-expanded",
    "false"
  );
  await capture();
});
