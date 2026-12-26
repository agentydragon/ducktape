# AT&T BGW320 gateway

Run the [read-only exporter](exporter.py) on the gateway LAN.

```sh
ATT_GATEWAY_URL=http://192.168.1.254 bb run //att_gateway:exporter_image_bin
```

`:9173/metrics` serves cached results. On fetch or parse failure only
`att_gateway_scrape_success{page} 0` remains for that page. Requests are
serial with `ATT_GATEWAY_PAGE_GAP_SECONDS` between pages. Bursts stall
the web UI, the only data source. [Poll and timeout settings](settings.py)

- Public [pages](pages.py) cover uptime (`sysinfo`), WAN/PON state and
  counters (`broadbandstatistics`), optical levels, thresholds and flags
  (`fiberstat`), and LAN links/errors (`lanstatistics`).
- `ATT_GATEWAY_ACCESS_CODE` from the device label unlocks NAT usage and
  per-source IPv4 sessions (`nattable`) plus the latest successful AT&T
  speed test per direction (`speed`).
- Optical readings assume tenths of a dBm per page documentation. September
  2026 community reports suggest uncalibrated scales on some firmware.
  Check firmware before treating trends as absolute measurements.

## Firewall logs

`events.ha` toggles redirect notifications. `logs.ha` holds minutes of
firewall drops. Neither provides link history.

The image's separate [syslog reconciler](syslog_reconciler.py) needs the
access code. It updates UDP forwarding on `syslog.ha` only on drift
(e.g. factory reset), reads back once and fails on mismatch.
Set `ATT_GATEWAY_SYSLOG__{ENABLED,SERVER,PORT,LEVEL}`.
