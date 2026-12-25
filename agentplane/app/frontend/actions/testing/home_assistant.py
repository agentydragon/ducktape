"""Shared Home Assistant receipt for the renderer suite and sticky heading regression test."""

from agentplane.app.frontend.actions.testing.action_presentation_cases import ActionExample

MANAGE_UPDATES = ActionExample(
    "home_assistant",
    "ha_manage_updates",
    {"action": "list", "categories": ["addons"], "include_skipped": False},
    {
        "success": True,
        "updates_available": 1,
        "skipped_count": 0,
        "updates": [
            {
                "entity_id": "update.weather_bridge",
                "name": "Weather Bridge",
                "installed_version": "1.0.0",
                "latest_version": "1.1.0",
            }
        ],
    },
    "Weather Bridge",
)
