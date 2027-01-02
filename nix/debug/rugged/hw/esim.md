# Dell Rugged 12 — 5G Modem / eSIM

## Hardware

- **Modem**: Foxconn DP25-42843-47
- **Capabilities**: GSM-UMTS, LTE, 5G NR
- **Interface**: MBIM (`/dev/wwan0mbim0`)
- **EID**: `89033023427100000000053696008750`

## NixOS Configuration

The [Rugged host config](../../../nixos/hosts/rugged/default.nix) enables
ModemManager and imports the [WWAN module](../../../nixos/hosts/rugged/foxconn-wwan.nix).
Those files are authoritative for declarative behavior; this page is the
hardware and manual-command reference.

## SIM Inventory (observed 2026-04-30)

This is a dated observation, not a live inventory. The physical Google Fi
micro-SIM was in one-based slot 1; the eUICC in slot 2 had no profiles after
the throttling investigation (see [FoxFlss notes](foxflss_wwan.md)).

| Slot | Type     | ICCID                         | Provider  | Status                              |
| ---- | -------- | ----------------------------- | --------- | ----------------------------------- |
| 1    | physical | `8901240270139815559`         | Google Fi | **active**, registered, throttled\* |
| 2    | eSIM     | (none — all profiles deleted) | —         | empty                               |

\* The 2026-04-30 capture showed about 7.3 KB/s TCP throughput while ICMP
and signaling were unaffected. The carrier-account explanation was a
hypothesis; later measurements and open verification are in
[modem TODOs](modem.md#todo) and the [throughput record](foxflss_wwan.md).

`mbimcli --ms-set-device-slot-mappings` uses zero-based indices: `0` selects
the physical SIM, `1` the eSIM. Stop ModemManager before changing the mapping;
query the current mapping before applying a change.

**Before provisioning an eSIM:** `lpac profile download` was observed to
wedge the modem's ISD-R, and recovery required a reboot. The same failure is
not verified for the `mmcli` activation path below; do not assume that path is
a workaround. See the [provisioning notes](foxflss_wwan.md#esim-provisioning-from-linux).

To activate a profile from a QR code (`LPA:1$<server>$<code>`):

```bash
sudo mmcli -m 0 -e --esim-activation-code='LPA:1$<server>$<code>'
```

## FCC unlock and recovery

FCC unlock and RF calibration are declared in the [WWAN module](../../../nixos/hosts/rugged/foxconn-wwan.nix).
For the manual recovery sequence, failed reset methods, and unresolved
libqmi replacement, use the [FoxFlss investigation](foxflss_wwan.md) and
[modem TODOs](modem.md#todo). eSIM profile downloads can wedge the
ISD-R and require a reboot; see the [provisioning notes](foxflss_wwan.md#esim-provisioning-from-linux).
Observed alternatives: the SDX72 rejects DMS Foxconn unlock commands;
MBIM radio-on does not persist, WWAN is absent from `rfkill`, and
`mmcli --reset` does not clear the lock. The FoxFlss investigation records
the reset effects and evidence.

## Google Fi APN

- APN: `h2g2`
- No username/password
- Authentication: None

## eSIM Slot Setup

The modem has two slots. This command uses zero-based slot indices, unlike
the one-based inventory table above:

- Slot 0: Physical SIM (status in the dated inventory above)
- Slot 1: Embedded eSIM

To switch to eSIM slot before using `lpac`:

```bash
# Stop ModemManager to release device
sudo systemctl stop ModemManager

# Switch to eSIM slot (slot 1, 0-based)
sudo nix-shell -p libmbim --run "mbimcli -d /dev/wwan0mbim0 --ms-set-device-slot-mappings=1"
```

## lpac Commands

```bash
# Environment (required for this modem)
export LPAC_APDU=mbim
export LPAC_APDU_MBIM_DEVICE=/dev/wwan0mbim0
export LPAC_APDU_MBIM_UIM_SLOT=2      # 1-based: 2 = slot index 1 (eSIM)
export LPAC_APDU_MBIM_USE_PROXY=1     # required for this modem

# Chip info
sudo nix-shell -p lpac --run 'LPAC_APDU=mbim LPAC_APDU_MBIM_DEVICE=/dev/wwan0mbim0 LPAC_APDU_MBIM_UIM_SLOT=2 LPAC_APDU_MBIM_USE_PROXY=1 lpac chip info'

# List profiles
sudo nix-shell -p lpac --run 'LPAC_APDU=mbim LPAC_APDU_MBIM_DEVICE=/dev/wwan0mbim0 LPAC_APDU_MBIM_UIM_SLOT=2 LPAC_APDU_MBIM_USE_PROXY=1 lpac profile list'

# Download profile (from QR code: LPA:1$server$code)
sudo nix-shell -p lpac --run 'LPAC_APDU=mbim ... lpac profile download -s <server> -m <matching-id>'

# Enable profile
sudo nix-shell -p lpac --run 'LPAC_APDU=mbim ... lpac profile enable <iccid>'
```

Decode a QR code to get the activation string:

```bash
nix-shell -p zbar --run "zbarimg --raw /path/to/qrcode.png"
```

## Useful Diagnostics

```bash
# ModemManager
mmcli -L
mmcli -m 0

# MBIM
sudo nix-shell -p libmbim --run "mbimcli -d /dev/wwan0mbim0 --query-device-caps"
sudo nix-shell -p libmbim --run "mbimcli -d /dev/wwan0mbim0 --query-radio-state"
sudo nix-shell -p libmbim --run "mbimcli -d /dev/wwan0mbim0 --ms-query-device-slot-mappings"
sudo nix-shell -p libmbim --run "mbimcli -d /dev/wwan0mbim0 --ms-query-slot-info-status=1"

# NetworkManager
nmcli device status
nmcli connection show

# Firmware update
fwupdmgr get-devices   # check modem shows up
fwupdmgr update        # update modem firmware if available
```

## References

- [lpac GitHub](https://github.com/estkme-group/lpac)
- [lpac MBIM driver source](https://github.com/estkme-group/lpac/blob/main/driver/apdu/mbim.c)
