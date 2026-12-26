# Home Assistant migration inventory

The 15 Leroy instance (Howleroi, SF, America/Los_Angeles, 2026.3.4) is a
**legacy reference** since 2026-06-27. [Current deployment](config-as-code.md)
and [migration work](TODO.md) target Kubernetes on OptiPlex. The retained
[deploy script](deploy.sh) uses the retired `homeassistant` SSH alias for
`root@10.0.0.3`. Its 15 Leroy key and Nix configuration are gone.

## Rai’s room

Use [room packages](packages/rai) for mappings. Verify device IDs before reuse.

- Ceiling group `light.rai_s_room_ceiling_lights`, nine rows under
  `light.{left,middle,right}_row_*`. Left covered closet, shelving and nook.
  Middle covered doorway, center and nightstand. Right covered desk, bed
  walkway and corner nightstand. `switch.adaptive_lighting_rai_room_lights`
  controlled adaptation. Govee bridge errors left `light.room_led_strip`
  and `light.side_leds` unavailable.
- Off, work and sleep/nook scenes. Remote on/off and switch toggle.
  Sleep lights at midnight, off at 06:00. Air-quality, CO₂ and state
  webhook inboxes were unavailable.
- Airthings `sensor.rai_s_room_*` supplied CO₂, humidity, temperature, VOCs,
  radon and pressure. [Indoor AQI](iaqi/README.md) records the local integration.
  Ecobee supplied motion, occupancy and temperature.
- Nook, room and hallway window sensors. Hallway leak detector
  `binary_sensor.rai_hallway_window_leak_detector_water_leak`.
  Decoupled `switch.rai_room_switch` measured draw. Pixel 6 tracked location and battery.

## Integration dependencies

- ZHA and Zigbee2MQTT **Edge** (`45df7312_zigbee2mqtt_edge`). Regular
  Zigbee2MQTT failed. Mosquitto, Matter Server and ESPHome Device Builder.
- UniFi U7 Pro, Reolink doorbell, contact sensors, Ecobee, Sensibo,
  TP-Link, Local Tuya, Govee, Tesla and Moonraker/Klipper.
- Chromecast, Google Home, Spotify, OpenAI, Whisper, Piper, openWakeWord
  and LLM Vision. InfluxDB, Grafana and Opower for history and energy.
