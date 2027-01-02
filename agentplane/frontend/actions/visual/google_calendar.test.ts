import { expect } from "playwright/test";
import { visual, mobile } from "../../../../testing/frontend_visual/visual_page";
import { type Example, presentations, mountExample } from "./presentation_cases";

const CALENDAR_ID = "facilities@example.test";
const CALENDAR_NAME = "Facilities calendar";
const CALENDAR_RECORDED_NAME = "Facilities schedule";
const CALENDAR_URL = "https://calendar.google.com/calendar?cid=ZmFjaWxpdGllc0BleGFtcGxlLnRlc3Q";
const CALENDAR_LOCAL_RANGE = "Mon, Nov 23, 2026 · 5:00 PM – 5:30 PM";

const calendar = {
  async checkPreview(surface, link) {
    await expect(link).toHaveAttribute("href", CALENDAR_URL);
    await expect(surface.getByText(CALENDAR_ID, { exact: true })).toHaveCount(0);
  },
  async checkRaw(receipt, history, example) {
    const rawKey = example.name === "list_events" ? "calendar_id" : "event_id";
    for (const surface of [receipt, history] as const) {
      const rawSwitch = surface.getByRole("switch", { name: "Raw", exact: true });
      await rawSwitch.press("Space");
      await expect(rawSwitch).toBeChecked();
      await expect(surface).toContainText(`"${rawKey}": "${example.arguments[rawKey]}"`);
    }
  },
} satisfies Partial<Example>;
const event = {
  ...calendar,
  async checkResult(receipt, example) {
    await expect(receipt.getByText(String(example.arguments.event_id), { exact: true })).toHaveCount(0);
  },
} satisfies Partial<Example>;

presentations("google_calendar", [
  {
    name: "create_event",
    checkPreview: calendar.checkPreview,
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
    compact: ["Facilities calendar", "Changes: title, location, attendees, reminders"],
    expanded: ["Entire recurring series", "Remove all attendees"],
    async checkExpanded(sidebar) {
      const page = sidebar.page();
      const when = sidebar.getByRole("button", { name: CALENDAR_LOCAL_RANGE, exact: true });
      await when.hover();
      const tooltip = page.getByRole("tooltip");
      await expect(tooltip).toContainText("2026-11-23T09:00:00-08:00 · America/Los_Angeles");
      await page.mouse.move(0, 0);
      await expect(tooltip).toHaveCount(0);
      await sidebar.getByRole("link", { name: "Facilities coordination", exact: true }).focus();
      await page.keyboard.press("Tab");
      await expect(when).toBeFocused();
      await expect(tooltip).toContainText("2026-11-23T09:30:00-08:00 · America/Los_Angeles");
      await when.click();
      await expect(tooltip).toBeVisible();
      await sidebar.locator(".agentplane-actions-sidebar-expand").focus();
    },
    pendingText: ["Entire recurring series", "Remove all attendees"],
    ...event,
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
    compact: ["Facilities coordination", "Only this occurrence"],
    async checkPending(pending) {
      await expect(pending).toContainText("Only this occurrence");
      const eventLink = pending.getByRole("link", { name: "Facilities coordination", exact: true });
      await expect(eventLink).toHaveAttribute(
        "href",
        "https://calendar.google.com/calendar/event?eid=facilities-series_20261130T170000Z"
      );
    },
    async checkRaw(receipt) {
      await expect(receipt.getByRole("link", { name: "Facilities coordination", exact: true })).toHaveCount(0);
      const rawSwitch = receipt.getByRole("switch", { name: "Raw", exact: true });
      await rawSwitch.press("Space");
      await expect(rawSwitch).toBeChecked();
      await expect(receipt).toContainText('"event_id": "facilities-series_20261130T170000Z"');
      await expect(receipt).toContainText(`"calendar_id": "${CALENDAR_ID}"`);
      await expect(receipt).toContainText('"content": []');
      await expect(receipt).toContainText('"result": null');
    },
    checkPreview: calendar.checkPreview,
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
    approval: "compact",
    ...event,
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
    approval: "compact",
    compact: [CALENDAR_NAME, CALENDAR_ID],
    expanded: ["Ending after"],
    async checkExpanded(sidebar) {
      await expect(sidebar).toContainText("Starting before");
    },
    async checkResult(receipt) {
      const calendarLink = receipt.getByRole("link", { name: CALENDAR_RECORDED_NAME, exact: true });
      await expect(calendarLink).toHaveAttribute("href", CALENDAR_URL);
      await expect(calendarLink).toHaveCount(1);
      await expect(receipt.getByText(CALENDAR_ID, { exact: true })).toHaveCount(0);
    },
    ...calendar,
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
    approval: "compact",
    checkPreview: calendar.checkPreview,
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
