import type { Example } from "./presentation_cases";

export const manageUpdates: Example = {
  name: "ha_manage_updates",
  arguments: { action: "list", categories: ["addons"], include_skipped: false },
  result: {
    success: true,
    updates_available: 1,
    skipped_count: 0,
    updates: [
      {
        entity_id: "update.weather_bridge",
        name: "Weather Bridge",
        installed_version: "1.0.0",
        latest_version: "1.1.0",
      },
    ],
  },
  resultText: "Weather Bridge",
};
