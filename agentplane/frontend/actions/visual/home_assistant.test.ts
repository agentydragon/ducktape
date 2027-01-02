import { expect } from "playwright/test";
import { manageUpdates } from "./manage_updates";
import { presentations } from "./presentation_cases";

presentations("home_assistant", [
  {
    name: "ha_eval_template",
    arguments: { template: "{{ 12 + 5 }}", timeout: 3 },
    result: { success: true, template: "{{ 12 + 5 }}", result: "17" },
    resultText: "17",
  },
  {
    name: "ha_get_app",
    arguments: { source: "installed", query: "weather" },
    result: {
      success: true,
      addons: [{ name: "Weather Bridge", slug: "weather_bridge", state: "started", version: "1.4.0", installed: true }],
      summary: { total_installed: 1 },
    },
    resultText: "Weather Bridge",
  },
  {
    name: "ha_get_blueprint",
    arguments: { domain: "automation" },
    result: {
      success: true,
      blueprints: [{ path: "sample/study.yaml", name: "Study lighting", description: "Turn on a desk lamp at dusk" }],
    },
    resultText: "Study lighting",
    compactCardExpands: false,
  },
  {
    name: "ha_get_hacs_info",
    arguments: { action: "search", query: "study", installed_only: false },
    result: {
      success: true,
      query: "study",
      count: 1,
      has_more: false,
      results: [
        {
          name: "Study Lighting",
          full_name: "example/study-lighting",
          installed_version: "1.0.0",
          available_version: "1.1.0",
        },
      ],
    },
    resultText: "Study Lighting",
  },
  {
    name: "ha_get_skill_guide",
    arguments: { skill: "home-assistant-best-practices", file: "SKILL.md" },
    result: {
      success: true,
      skill: "home-assistant-best-practices",
      file: "SKILL.md",
      content: "# Automation review\nReview triggers before saving.",
    },
    resultText: "Review triggers before saving",
    compactCardExpands: false,
  },
  {
    name: "ha_import_blueprint",
    arguments: { url: "https://example.test/blueprints/study.yaml", overwrite: false },
    result: {
      success: true,
      message: "Successfully imported blueprint",
      url: "https://example.test/blueprints/study.yaml",
      imported_blueprint: { name: "Study lighting", path: "sample/study.yaml" },
      overrides_existing: false,
    },
    resultText: "Study lighting",
  },
  {
    name: "ha_manage_app",
    arguments: { slug: "weather_bridge", action: "start" },
    result: {
      success: true,
      message: "App (add-on) weather_bridge start completed.",
      action: "start",
      slug: "weather_bridge",
    },
    resultText: "start completed",
  },
  {
    name: "ha_manage_backup",
    arguments: { scope: "edits", action: "list", domain: "automation", limit: 5 },
    result: {
      success: true,
      data: {
        backups: [
          { backup_name: "automation-study-2026-10-12.json", domain: "automation", entity_id: "automation.study" },
        ],
        count: 1,
      },
    },
    resultText: "automation.study",
  },
  {
    name: "ha_manage_energy_prefs",
    arguments: { mode: "add_device", stat_consumption: "sensor.desk_energy" },
    result: {
      success: true,
      message: "Energy device added",
      mode: "add_device",
      target_key: "device_consumption",
      new_count: 1,
    },
    resultText: "Energy device added",
  },
  {
    name: "ha_manage_hacs",
    arguments: { action: "add_repository", repository: "example/study-lighting", category: "integration" },
    result: {
      success: true,
      message: "Registered example/study-lighting",
      data: { name: "Study Lighting", full_name: "example/study-lighting" },
    },
    resultText: "Registered example/study-lighting",
  },
  {
    name: "ha_manage_pipeline",
    arguments: { action: "list" },
    result: {
      success: true,
      operation: "list",
      pipelines: [{ id: "pipeline-study", name: "Study voice", language: "en" }],
      preferred_pipeline: "pipeline-study",
    },
    resultText: "Study voice",
  },
  {
    name: "ha_manage_radio",
    arguments: { radio: "zigbee", action: "network_status" },
    result: {
      success: true,
      radio: "zigbee",
      action: "network_status",
      data: { status: "online", devices: [{ name: "Study sensor" }] },
    },
    resultText: "Online",
  },
  {
    name: "ha_manage_theme",
    arguments: { action: "set", theme_name: "Slate", mode: "dark" },
    result: {
      success: true,
      data: { theme: "Slate", mode: "dark", default_theme: "default", default_dark_theme: "Slate" },
    },
    resultText: "Slate",
  },
  manageUpdates,
  {
    name: "ha_reload_core",
    arguments: { target: "automation" },
    result: {
      success: true,
      message: "Successfully reloaded automation",
      target: "automation",
      service: "automation.reload",
    },
    resultText: "Successfully reloaded automation",
    compactCardExpands: false,
  },
  {
    name: "ha_report_issue",
    arguments: { tool_call_count: 2 },
    result: {
      success: true,
      suggested_title: "Intermittent automation refresh failure",
      log_count: 4,
      formatted_report: "## Diagnostic summary\nAn example integration reported a refresh timeout.",
    },
    resultText: "Intermittent automation refresh failure",
  },
  {
    name: "ha_restart",
    arguments: { confirm: true },
    result: {
      success: true,
      message: "Home Assistant restart initiated. The system will be unavailable for 1-5 minutes.",
      warnings: ["Connection will be lost during restart."],
    },
    resultText: "Restart initiated",
  },
  {
    name: "ha_config_get_automation",
    approval: "compact",
    arguments: { identifier: "automation.study_lighting" },
    result: {
      success: true,
      action: "get",
      automation_id: "automation.study_lighting",
      config: {
        alias: "Study lighting",
        triggers: [{ trigger: "time", at: "18:00:00" }],
        conditions: [],
        actions: [{ action: "light.turn_on", target: { entity_id: "light.study" } }],
      },
    },
    resultText: "Study lighting",
    compactCardExpands: false,
  },
  {
    name: "ha_config_set_automation",
    async afterPending(pending) {
      await expect(pending.getByText("Study Lighting", { exact: false })).toBeVisible();
      const config = pending.getByRole("button", { name: "Show configuration", exact: true });
      await expect(config).toHaveAttribute("aria-expanded", "false");
      await config.click();
      await expect(pending.locator(".cm-editor").first()).toBeVisible();
    },
    arguments: {
      identifier: "automation.study_lighting",
      config: {
        alias: "Study lighting",
        triggers: [{ trigger: "time", at: "18:00:00" }],
        conditions: [],
        actions: [{ action: "light.turn_on", target: { entity_id: "light.study" } }],
      },
      wait: true,
    },
    result: {
      success: true,
      action: "update",
      entity_id: "automation.study_lighting",
      warnings: ["Configuration saved; the automation is not yet queryable."],
    },
    resultText: "not yet queryable",
  },
  {
    name: "ha_config_remove_automation",
    arguments: { identifier: "automation.study_lighting", wait: true },
    result: {
      success: true,
      action: "delete",
      automation_id: "automation.study_lighting",
      warnings: ["Removal has not yet been observed."],
    },
    resultText: "Removal has not yet been observed",
  },
  {
    name: "ha_config_get_scene",
    approval: "compact",
    arguments: { scene_id: "scene.reading" },
    result: {
      success: true,
      action: "get",
      scene_id: "scene.reading",
      config: { name: "Reading scene", entities: { "light.reading_lamp": { state: "on", brightness: 142 } } },
    },
    resultText: "Reading scene",
    compactCardExpands: false,
  },
  {
    name: "ha_config_set_scene",
    arguments: {
      scene_id: "scene.reading",
      config: { name: "Reading scene", entities: { "light.reading_lamp": { state: "on", brightness: 142 } } },
      wait: false,
    },
    result: { success: true, action: "update", scene_id: "scene.reading" },
    resultText: "scene.reading",
  },
  {
    name: "ha_config_remove_scene",
    arguments: { scene_id: "scene.reading", wait: true },
    result: { success: true, action: "delete", scene_id: "scene.reading" },
    resultText: "Delete",
  },
  {
    name: "ha_config_get_script",
    approval: "compact",
    arguments: { script_id: "script.read_a_book" },
    result: {
      success: true,
      action: "get",
      script_id: "script.read_a_book",
      config: {
        alias: "Read a book",
        sequence: [{ action: "light.turn_on", target: { entity_id: "light.reading_lamp" } }],
      },
    },
    resultText: "Read a book",
    compactCardExpands: false,
  },
  {
    name: "ha_config_set_script",
    arguments: {
      script_id: "read_a_book",
      config: {
        alias: "Read a book",
        sequence: [{ action: "light.turn_on", target: { entity_id: "light.reading_lamp" } }],
      },
      wait: true,
    },
    result: { success: true, action: "upsert", script_id: "script.read_a_book", entity_id: "script.read_a_book" },
    resultText: "script.read_a_book",
  },
  {
    name: "ha_config_remove_script",
    arguments: { script_id: "script.read_a_book", wait: true },
    result: { success: true, action: "delete", script_id: "script.read_a_book" },
    resultText: "Delete",
  },
  {
    name: "ha_config_get_dashboard",
    arguments: { url_path: "study-panel", entity_id: "light.study", mode: "search" },
    result: {
      success: true,
      action: "find_card",
      url_path: "study-panel",
      matches: [{ type: "tile", heading: "Study lamp", entity_id: "light.study" }],
      match_count: 1,
    },
    resultText: "light.study",
  },
  {
    name: "ha_config_set_dashboard",
    arguments: {
      url_path: "study-panel",
      title: "Study panel",
      require_admin: true,
      show_in_sidebar: false,
      config: { views: [{ title: "Study", cards: [] }] },
    },
    result: {
      success: true,
      message: "Dashboard study-panel updated successfully",
      action: "update",
      url_path: "study-panel",
      dashboard_created: false,
      config_updated: true,
      metadata_updated: true,
    },
    resultText: "updated successfully",
  },
  {
    name: "ha_config_delete_dashboard",
    arguments: { url_path: "study-panel" },
    result: {
      success: true,
      message: "Dashboard already deleted or does not exist",
      action: "delete",
      url_path: "study-panel",
    },
    resultText: "already deleted",
    compactCardExpands: false,
  },
  {
    name: "ha_config_list_dashboard_resources",
    approval: "compact",
    compactCardExpands: false,
    arguments: { limit: 10 },
    result: {
      success: true,
      resources: [{ url: "/local/study-card.js", type: "module", id: "resource-study" }],
      count: 1,
    },
    resultText: "/local/study-card.js",
  },
  {
    name: "ha_config_set_dashboard_resource",
    arguments: { url: "/local/study-card.js", resource_type: "module" },
    result: { success: true, action: "create", resource_id: "resource-study", url: "/local/study-card.js" },
    resultText: "/local/study-card.js",
  },
  {
    name: "ha_config_delete_dashboard_resource",
    arguments: { resource_id: "resource-study" },
    result: {
      success: true,
      message: "Resource deleted successfully",
      action: "delete",
      resource_id: "resource-study",
    },
    resultText: "deleted successfully",
    compactCardExpands: false,
  },
  {
    name: "ha_config_get_category",
    approval: "compact",
    arguments: { scope: "automation" },
    result: {
      success: true,
      scope: "automation",
      count: 1,
      categories: [{ category_id: "lighting", name: "Lighting", icon: "mdi:lightbulb" }],
    },
    resultText: "Lighting",
    compactCardExpands: false,
  },
  {
    name: "ha_config_set_category",
    arguments: { scope: "automation", name: "Study routines", icon: "mdi:desk" },
    result: {
      success: true,
      scope: "automation",
      category_id: "study-routines",
      category_data: { name: "Study routines", icon: "mdi:desk" },
    },
    resultText: "Study routines",
  },
  {
    name: "ha_config_remove_category",
    arguments: { scope: "automation", category_id: "lighting" },
    result: { success: true, message: "Successfully deleted category", scope: "automation", category_id: "lighting" },
    resultText: "deleted category",
    compactCardExpands: false,
  },
  {
    name: "ha_config_get_label",
    approval: "compact",
    arguments: { label_id: "maintenance" },
    result: {
      success: true,
      label_id: "maintenance",
      label: { name: "Maintenance", color: "blue", icon: "mdi:tools" },
    },
    resultText: "Maintenance",
    compactCardExpands: false,
  },
  {
    name: "ha_config_set_label",
    arguments: { name: "Maintenance", color: "blue" },
    result: { success: true, label_id: "maintenance", label_data: { name: "Maintenance", color: "blue" } },
    resultText: "Maintenance",
  },
  {
    name: "ha_config_remove_label",
    arguments: { label_id: "maintenance" },
    result: { success: true, message: "Successfully deleted label", label_id: "maintenance" },
    resultText: "deleted label",
    compactCardExpands: false,
  },
  {
    name: "ha_config_list_groups",
    approval: "compact",
    compactCardExpands: false,
    arguments: { limit: 5 },
    result: { success: true, groups: [{ entity_id: "group.study_lights", name: "Study lights", state: "off" }] },
    resultText: "Study lights",
  },
  {
    name: "ha_config_set_group",
    arguments: {
      object_id: "study_lights",
      name: "Study lights",
      add_entities: ["light.study"],
      remove_entities: ["light.old_lamp"],
    },
    result: {
      success: true,
      message: "Successfully updated group",
      entity_id: "group.study_lights",
      object_id: "study_lights",
      updated_fields: ["add_entities", "remove_entities"],
    },
    resultText: "updated group",
  },
  {
    name: "ha_config_remove_group",
    arguments: { object_id: "study_lights", wait: true },
    result: {
      success: true,
      message: "Successfully removed group",
      entity_id: "group.study_lights",
      object_id: "study_lights",
    },
    resultText: "removed group",
  },
  {
    name: "ha_config_list_helpers",
    approval: "compact",
    compactCardExpands: false,
    arguments: { helper_type: "input_boolean", limit: 5 },
    result: {
      success: true,
      helper_type: "input_boolean",
      count: 1,
      helpers: [{ name: "Desk occupied", entity_id: "input_boolean.desk_occupied" }],
    },
    resultText: "Desk occupied",
  },
  {
    name: "ha_config_set_helper",
    arguments: { helper_type: "input_boolean", action: "create", name: "Desk occupied", initial: false },
    result: {
      success: true,
      message: "Helper created",
      action: "create",
      helper_type: "input_boolean",
      entity_id: "input_boolean.desk_occupied",
    },
    resultText: "Helper created",
  },
  {
    name: "ha_remove_helpers_integrations",
    arguments: { target: "input_boolean.desk_occupied", helper_type: "input_boolean", confirm: true },
    result: {
      success: true,
      message: "Helper input_boolean.desk_occupied removed",
      entity_id: "input_boolean.desk_occupied",
    },
    resultText: "desk_occupied removed",
  },
  {
    name: "ha_set_area_or_floor",
    arguments: { kind: "area", name: "Study", floor_id: "ground" },
    result: { success: true, message: "Area Study created", kind: "area", area: { name: "Study", floor_id: "ground" } },
    resultText: "Study created",
  },
  {
    name: "ha_remove_area_or_floor",
    arguments: { kind: "area", id: "study" },
    result: { success: true, message: "Area study removed", kind: "area", area_id: "study" },
    resultText: "study removed",
  },
  {
    name: "ha_get_zone",
    arguments: { zone_id: "zone.station" },
    result: { success: true, zone: { entity_id: "zone.station", name: "Station", radius: 100 } },
    resultText: "Station",
    compactCardExpands: false,
  },
  {
    name: "ha_set_zone",
    arguments: { zone_id: "zone.station", name: "Station", radius: 120 },
    result: { success: true, zone_data: { name: "Station", radius: 120 }, updated_fields: ["radius"] },
    resultText: "Station",
  },
  {
    name: "ha_remove_zone",
    arguments: { zone_id: "zone.station" },
    result: { success: true, message: "Successfully deleted zone", zone_id: "zone.station" },
    resultText: "deleted zone",
    compactCardExpands: false,
  },
  {
    name: "ha_set_device",
    arguments: { device_id: "device-study-sensor", name: "Study sensor", area_id: "study" },
    result: { success: true, device_id: "device-study-sensor", name: "Study sensor", area_id: "study" },
    resultText: "Study sensor",
  },
  {
    name: "ha_remove_device",
    arguments: { device_id: "device-study-sensor" },
    result: {
      success: true,
      message: "Removed Study sensor",
      device_id: "device-study-sensor",
      device_name: "Study sensor",
      config_entries_removed: 1,
    },
    resultText: "Removed Study sensor",
    compactCardExpands: false,
  },
  {
    name: "ha_set_entity",
    arguments: { entity_id: "light.study", name: "Study lamp", area_id: "study", enabled: true },
    result: { success: true, entity_id: "light.study", name: "Study lamp", updated_fields: ["name", "area_id"] },
    resultText: "Study lamp",
  },
  {
    name: "ha_remove_entity",
    arguments: { entity_id: "light.study" },
    result: { success: true, entity_id: "light.study" },
    resultText: "Entity removed",
    compactCardExpands: false,
  },
  {
    name: "ha_set_integration",
    arguments: { entry_id: "weather-source", enabled: false },
    result: {
      success: true,
      message: "Integration disabled successfully",
      entry_id: "weather-source",
      require_restart: false,
      note: "Integration has been unloaded.",
    },
    resultText: "disabled successfully",
  },
  {
    name: "ha_get_history",
    arguments: { entity_ids: ["sensor.study_temperature"], start_time: "2026-10-12T00:00:00Z" },
    result: {
      success: true,
      source: "history",
      entities: [
        { entity_id: "sensor.study_temperature", states: [{ state: "21.5", last_changed: "2026-10-12T07:05:00Z" }] },
      ],
    },
    resultText: "21.5",
  },
  {
    name: "ha_get_logs",
    arguments: { source: "error_log", level: "warning", search: "retry", limit: 10 },
    result: {
      success: true,
      source: "error_log",
      log: "2026-10-12T07:05:00Z WARNING Sensor refresh will retry",
      returned_lines: 1,
      total_lines: 1,
    },
    resultText: "Sensor refresh will retry",
  },
  {
    name: "ha_get_automation_traces",
    arguments: { automation_id: "automation.evening_lighting", limit: 2 },
    result: {
      success: true,
      automation_id: "automation.evening_lighting",
      trace_count: 1,
      total_available: 1,
      has_more: false,
      traces: [
        {
          run_id: "trace-afac",
          state: "stopped",
          timestamp: { start: "2026-10-12T07:05:00Z" },
          trigger: "Time trigger",
        },
      ],
    },
    resultText: "Time trigger",
  },
  {
    name: "ha_get_camera_image",
    arguments: { entity_id: "camera.entry_preview", width: 64 },
    result: null,
    resultText: "Camera snapshot",
    wireResult: {
      content: [
        {
          type: "image",
          mimeType: "image/png",
          data: "iVBORw0KGgoAAAANSUhEUgAAAEAAAAAkCAAAAAAcZ2NOAAAAt0lEQVR4nIXBAUYDAACG0e9ASTKZZCZJJpPMzCTJZJKkI2SSJJMkM5OZSZJJkiTJTMfqBt//HnPJmWM+6TgWknPHYnLhKCSXjqXkylFMrh3LSdexktw4Ssmto5zcOVaTe8da0nOsJ33HRjJwVJIHx2YydFSTkWMrGTu2k0dHLXly1JNnRyN5cTSTiWMneXXsJm+OveTdsZ98OFrJp+Mg+XK0k2/HYfLjOEp+HcfJ1HGSzBynyZ/7B5uCPiWcEdBMAAAAAElFTkSuQmCC",
        },
      ],
    },
  },
  {
    name: "ha_get_system_health",
    arguments: { include: "config_check" },
    result: {
      success: true,
      component_count: 1,
      health_info: { homeassistant: { version: "2026.10.1" } },
      config_check: { result: "valid" },
    },
    resultText: "2026.10.1",
  },
  {
    name: "ha_get_operation_status",
    arguments: { operation_id: "operation-review", timeout_seconds: 0 },
    result: {
      operation_id: "operation-review",
      status: "pending",
      entity_id: "light.study",
      action: "off",
      time_remaining_ms: 800,
      expected_state: "off",
    },
    resultText: "Pending",
  },
  {
    name: "ha_get_entity_exposure",
    arguments: { entity_id: "light.study" },
    result: {
      success: true,
      entity_id: "light.study",
      exposed_to: { conversation: true, google_assistant: false },
      has_custom_settings: true,
      is_exposed_anywhere: true,
    },
    resultText: "conversation",
    compactCardExpands: false,
  },
  {
    name: "ha_get_integration",
    arguments: { query: "weather", limit: 10 },
    result: {
      success: true,
      entries: [{ entry_id: "sample-weather", title: "Weather station", domain: "weather", state: "loaded" }],
      state_summary: { loaded: 1 },
    },
    resultText: "Weather station",
  },
  {
    name: "ha_get_todo",
    arguments: { entity_id: "todo.maintenance", status: "needs_action" },
    result: {
      success: true,
      entity_id: "todo.maintenance",
      count: 1,
      status_filter: "needs_action",
      items: [{ uid: "item-1", summary: "Replace filter", status: "needs_action", due: "2026-10-15" }],
    },
    resultText: "Replace filter",
  },
  {
    name: "ha_set_todo_item",
    arguments: { entity_id: "todo.maintenance", item: "Replace filter", status: "completed" },
    result: {
      success: true,
      entity_id: "todo.maintenance",
      item: "Replace filter",
      updates: { status: "completed" },
      message: "Successfully updated 'Replace filter' in todo.maintenance",
    },
    resultText: "completed",
  },
  {
    name: "ha_remove_todo_item",
    arguments: { entity_id: "todo.maintenance", item: "Replace filter" },
    result: { success: true, entity_id: "todo.maintenance", item: "Replace filter" },
    resultText: "Item removed",
    compactCardExpands: false,
  },
  {
    name: "ha_config_get_calendar_events",
    arguments: { entity_id: "calendar.maintenance", start: "2026-10-12", end: "2026-10-14" },
    result: {
      success: true,
      entity_id: "calendar.maintenance",
      events: [{ summary: "Service appointment", start: { date: "2026-10-13" }, end: { date: "2026-10-14" } }],
      count: 1,
      total_available: 1,
    },
    resultText: "Service appointment",
  },
  {
    name: "ha_config_set_calendar_event",
    arguments: {
      entity_id: "calendar.maintenance",
      summary: "Replace filter",
      start: "2026-10-13",
      end: "2026-10-14",
      rrule: "FREQ=MONTHLY;COUNT=3",
    },
    result: {
      success: true,
      entity_id: "calendar.maintenance",
      event: { summary: "Replace filter", start: "2026-10-13", end: "2026-10-14", rrule: "FREQ=MONTHLY;COUNT=3" },
    },
    resultText: "Event created",
  },
  {
    name: "ha_config_remove_calendar_event",
    arguments: {
      entity_id: "calendar.maintenance",
      uid: "event-maintenance",
      recurrence_id: "2026-10-13",
      recurrence_range: "THIS_AND_FUTURE",
    },
    result: {
      success: true,
      entity_id: "calendar.maintenance",
      uid: "event-maintenance",
      recurrence_id: "2026-10-13",
      recurrence_range: "THIS_AND_FUTURE",
    },
    resultText: "Deletion confirmed",
  },
  {
    name: "ha_call_service",
    arguments: {
      domain: "fan",
      service: "set_percentage",
      entity_id: "fan.greenhouse",
      data: { percentage: 35 },
      wait: true,
    },
    result: {
      success: true,
      domain: "fan",
      service: "set_percentage",
      message: "Successfully executed fan.set_percentage",
      entity_id: "fan.greenhouse",
      result: [{ entity_id: "fan.greenhouse", friendly_name: "Greenhouse fan", state: "on" }],
    },
    resultText: "Successfully executed fan.set_percentage",
  },
  {
    name: "ha_call_event",
    arguments: { event_type: "greenhouse_report", data: { summary: "Temperature check" } },
    result: { success: true, event_type: "greenhouse_report", message: "Event greenhouse_report fired." },
    resultText: "Event greenhouse_report fired.",
  },
  {
    name: "ha_bulk_control",
    arguments: { selector: { domain: "fan", area_ids: ["greenhouse"] }, action: "off", dry_run: true, parallel: false },
    result: { success: true, message: "Dry run · 2 targets matched", results: [] },
    resultText: "Dry run · 2 targets matched",
  },
  {
    name: "ha_get_state",
    async checkReceipt(receipt) {
      await expect(receipt.getByRole("link", { name: "Greenhouse temperature", exact: true })).toBeVisible();
      await expect(receipt.getByText("sensor.greenhouse_temperature", { exact: true })).toHaveCount(0);
    },
    arguments: { entity_id: "sensor.greenhouse_temperature" },
    result: {
      data: {
        entity_id: "sensor.greenhouse_temperature",
        state: "21.5",
        attributes: { friendly_name: "Greenhouse temperature", unit_of_measurement: "°C" },
      },
      metadata: { timezone: "America/Los_Angeles" },
    },
    resultText: "21.5 °C",
  },
  {
    name: "ha_get_entity",
    async checkReceipt(receipt) {
      await expect(receipt.getByRole("link", { name: "Greenhouse fan", exact: true })).toBeVisible();
      await expect(receipt.getByText("fan.greenhouse", { exact: true })).toHaveCount(0);
    },
    arguments: { entity_id: "fan.greenhouse" },
    result: {
      success: true,
      entity_id: "fan.greenhouse",
      entity_entry: { entity_id: "fan.greenhouse", name: "Greenhouse fan" },
    },
    resultText: "Greenhouse fan",
  },
  {
    name: "ha_get_device",
    arguments: { entity_id: "fan.greenhouse" },
    result: {
      success: true,
      device: {
        device_id: "device-1",
        name_by_user: "Greenhouse controller",
        manufacturer: "Example",
        model: "Airflow controller",
        entities: [{ entity_id: "fan.greenhouse", friendly_name: "Greenhouse fan", state: "on" }],
      },
    },
    resultText: "Greenhouse controller",
  },
  {
    name: "ha_search",
    arguments: { query: "greenhouse", domain_filter: "fan", limit: 12 },
    result: {
      entities: [{ entity_id: "fan.greenhouse", friendly_name: "Greenhouse fan", state: "on" }],
      count: 1,
      total_matches: 1,
      has_more: false,
    },
    resultText: "Greenhouse fan",
  },
  {
    name: "ha_get_overview",
    arguments: { domains: ["sensor"], include_state: true },
    result: {
      domains: {
        sensor: {
          count: 1,
          entities: [
            {
              entity_id: "sensor.greenhouse_temperature",
              state: "21.5",
              attributes: { friendly_name: "Greenhouse temperature", unit_of_measurement: "°C" },
            },
          ],
        },
      },
      system_summary: { version: "2026.11" },
    },
    resultText: "Greenhouse temperature",
  },
  {
    name: "ha_list_floors_areas",
    arguments: {},
    result: {
      success: true,
      floors: [{ name: "Ground floor", areas: [{ name: "Greenhouse" }, { name: "Workshop" }] }],
      unassigned_areas: [],
    },
    resultText: "Greenhouse, Workshop",
  },
  {
    name: "ha_list_services",
    arguments: { domain: "fan" },
    result: {
      success: true,
      services: { "fan.set_percentage": { name: "Set fan speed", description: "Set the percentage speed." } },
    },
    resultText: "Set fan speed",
  },
]);
