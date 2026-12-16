[![Latest Release](https://img.shields.io/github/v/release/S7R4nG3/refconnect?label=Latest%20Release)](https://github.com/S7R4nG3/refconnect/releases/latest)   [![Dependabot Updates](https://github.com/S7R4nG3/refconnect/actions/workflows/dependabot/dependabot-updates/badge.svg)](https://github.com/S7R4nG3/refconnect/actions/workflows/dependabot/dependabot-updates)     [![Build Status](https://github.com/S7R4nG3/refconnect/actions/workflows/ci.yml/badge.svg)](https://github.com/S7R4nG3/refconnect/actions/workflows/ci.yml)

# RefConnect

A D-STAR reflector client for macOS, Windows, and Linux that connects your D-STAR radio to internet-based reflectors via serial port. Supports DExtra (XRF), DPlus (REF), XLX, URF, and DCS reflectors, and can link directly to a repeater's gateway.

![RefConnect Screenshot](docs/screenshot.png)

--- 

## Features

- Multi-OS Support! (Linux/MacOS/Windows)
- Connect to REF/XRF/XLX/URF/DCS reflectors via the DPlus, DExtra and DCS protocols
- Link straight to a repeater's gateway (DPlus, DExtra or DCS) with the Reflector ⟷ Repeater switch
- Supports ICOM (DV Gateway Terminal) and Kenwood (MMDVM) radio protocols
- Automatic radio detection — recognises the Icom IC-705, ID-52 and ID-52 PLUS and the Kenwood TH-D75 (USB, or Bluetooth on Linux and Windows), picks the right port and protocol, and probes unidentified ports for an Icom radio (e.g. an IC-9700 on its DATA jack via a USB-serial cable)
- Warns when the radio isn't answering (usually not in DV Gateway Terminal mode) and shows the menu steps to fix it
- Link quality indicator — green, yellow, orange or red, from the packet loss, jitter and keepalives on your link, to spot network trouble
- Last Heard list — time, callsign, the station's slow-data text message and target, with RX/TX lights for live activity
- Only the linked module's traffic reaches your radio — other modules on the same reflector or repeater are filtered out
- Radio Check — hear how you sound: while disconnected, your next transmission plays back on your radio as soon as you unkey
- Optional APRS — forwards the GPS position from your radio's transmissions to APRS-IS and the reflector (D-PRS); with APRS off, your position stays off the air, even if the radio embeds GPS
- Saved profiles with friendly names, sorting (saved order, A–Z, most recent) and last-used memory
- Checks for new releases on launch
- Dark, light, or system theme support
- Timestamped activity log

## Simple Setup

MacOs & Linux:

```shell
curl -fsSL https://raw.githubusercontent.com/S7R4nG3/refconnect/main/configs/setup.sh | sh
```

Windows:

```powershell
iwr -useb https://raw.githubusercontent.com/S7R4nG3/refconnect/main/configs/setup.ps1 | iex
```

Linux package repositories (amd64/arm64, updates via `apt upgrade` / `dnf upgrade`):

```shell
# Debian/Ubuntu
sudo curl -fsSLo /usr/share/keyrings/refconnect.gpg https://s7r4ng3.github.io/refconnect/refconnect.gpg
echo "deb [signed-by=/usr/share/keyrings/refconnect.gpg] https://s7r4ng3.github.io/refconnect/apt stable main" \
  | sudo tee /etc/apt/sources.list.d/refconnect.list
sudo apt update && sudo apt install refconnect

# Fedora/RHEL
sudo curl -fsSLo /etc/yum.repos.d/refconnect.repo https://s7r4ng3.github.io/refconnect/rpm/refconnect.repo
sudo dnf install refconnect
```

The `.deb`, `.rpm` and `.AppImage` files are also attached to each [release](https://github.com/S7R4nG3/refconnect/releases).

Linux builds need glibc 2.35 or newer (Ubuntu 22.04+, Debian 12+, Fedora 36+). Portable tarball fallback (`setup.sh` above) still works. See [docs/PACKAGING.md](docs/PACKAGING.md) for details.

Check out the [Wiki](https://github.com/S7R4nG3/refconnect/wiki) for more information!


## Configuration

On first launch, a default configuration is created at:

```
~/.config/refconnect/config.yaml
```

Key settings:

```yaml
version: 1
callsign: N0CALL
callsign_suffix: G
radio:
    port: /dev/cu.usbmodem1203
    protocol: DV-GW              # "DV-GW" (ICOM) or "MMDVM" (Kenwood)
reflectors:
    - name: REF001 C
      host: ref001.dstargateway.org
      port: 20001
      module: C
      protocol: DPlus
      label: International      # optional friendly name
    - name: W4ABC B             # a repeater profile
      host: w4abc.example.org
      port: 20001
      module: B
      protocol: DPlus
      repeater_call: W4ABC
last_used_reflector: "REF001 C"
ui:
    theme: system                # "dark", "light", or "system"
    log_max_lines: 500
    window_width: 960
    window_height: 720
    profile_sort: name           # "" (saved order), "name" or "recent"
```

| Field | Description |
|---|---|
| `callsign` | Your amateur radio callsign |
| `callsign_suffix` | Gateway module suffix (e.g. `G` for gateway). This is the 8th character of your callsign as shown in Via/Peer on reflector dashboards |
| `radio.port` | Serial port path for your radio |
| `radio.protocol` | `DV-GW` for ICOM radios, `MMDVM` for Kenwood radios. Baud rate is set automatically (38400 / 115200) |
| `reflectors` | Saved reflector and repeater profiles, selectable from the Connect panel |
| `reflectors[].label` | Optional friendly name shown in the Profile dropdown |
| `reflectors[].repeater_call` | Set on repeater profiles — the repeater's callsign (no module) |
| `last_used_reflector` | Profile reselected on the next launch |
| `aprs.enabled` | Turn APRS position reporting on or off (also the **Enable APRS** checkbox) |
| `ui.theme` | `dark`, `light`, or `system` |
| `ui.profile_sort` | Profile dropdown order: saved order (empty), `name` (A–Z) or `recent` |

## Usage

1. **Connect your radio** — Plug in your radio and turn it on. RefConnect detects supported radios, selects the right serial port and sets the protocol (ICOM or Kenwood) automatically; the hint under the port selector shows the radio's status. For a radio it doesn't recognise, select its port and choose the protocol yourself.
2. **Select a reflector or repeater** — Use the **Reflector ⟷ Repeater** switch at the top of the Connect panel, then choose a saved profile from the Profile dropdown, or fill in the fields to create a new one.
3. **Enter your callsign** — Set your callsign and gateway module suffix.
4. **Click Connect** — The status panel will update once the link is established. The connected profile is remembered and reselected automatically on the next launch.
5. **Transmit** — Key up on your radio! Welcome to D-STAR!

If the radio is found but doesn't answer, the hint under the port selector turns into a warning with the menu steps for your model — the usual cause is the radio not being in DV Gateway Terminal mode.

### Link quality

While linked, a coloured dot under the link state rates the connection, with the numbers behind it:

- **Packet loss** over the last minute, from gaps in the voice frames' sequence numbers and from missed keepalives. A keepalive that arrives late, as on a phone's Wi-Fi or mobile data, isn't counted as lost, so a missed one only counts a few seconds after the gap. It shows **—** until there are enough packets to give a meaningful rate (an idle link only gets a keepalive every few seconds).
- **Jitter**: how unevenly voice frames arrive, when there's been voice in the last minute.
- **Last packet**: how long since anything arrived from the reflector or repeater.

| Dot | Means |
|---|---|
| 🟢 Good | under 1% loss, and keepalives arriving on time |
| 🟡 Fair | 1–3% loss, or a keepalive late (nothing received for at least 3 s) |
| 🟠 Poor | 3–10% loss, or two or more keepalives missed in a row (at least 6 s) |
| 🔴 Bad | 10% or more loss, or nothing received for several keepalive intervals (at least 10 s) |

Hover over the dot to see a graph of the last 5 minutes' packet loss, a bar for every 10 seconds in the same colours. Faded bars come from only a few packets, such as an idle link's keepalives, where a single lost packet makes a large percentage.

Voice loss counts packets lost anywhere between the transmitting station and you. If only one station sounds choppy and the dot drops to yellow or worse while they talk, the problem is probably their connection; if everyone does, it's more likely yours. Loss of what *you* send can't be measured, since the reflector doesn't acknowledge it.

### Last Heard

The Status panel lists the last stations heard on your link, newest first: the time, callsign, the station's text message (from its radio's slow data) and the reflector or repeater module it went to. A station still transmitting is shown in bold — blue from the network, red for your own transmission — and the **RX** / **TX** lights beside the link state show live activity. Drag the divider between Status and Radio down to see more of the list.

The **Logs** button in the footer opens a timestamped activity log with connections, heard callsigns, and errors.

### Radio Check

To hear how you sound, press **Radio Check** (right of **Enable APRS**) while you're disconnected, then key up and talk. RefConnect opens your radio, records the transmission, and plays it back on your radio as soon as you unkey, then closes the radio again. Nothing is sent to a reflector. Press the button again to cancel at any point; keying up during playback also stops it. Radio Check isn't available while you're connected to a reflector or repeater, and **Connect** waits until a check finishes.

### Linking to a repeater

Flip the switch at the top of the Connect panel to **Repeater** to link to a repeater's gateway instead of a reflector. Enter the repeater's callsign in the **Repeater** field, its gateway address in **Host**, pick the **Module**, and choose the **Protocol** (DPlus by default, or DExtra / DCS). The switch is locked while you're connected — disconnect first to change modes.

### Saving profiles

The Connect panel keeps a list of saved profiles you can switch between via the **Profile** dropdown. Reflector and repeater profiles are listed separately — the dropdown shows the ones for the current mode, and each mode remembers its own selection.

- **Save profile** (floppy-disk icon beside the Profile dropdown) — captures the current fields and writes the entry into `config.yaml` under `reflectors`. The profile is keyed by a name derived from the form (e.g. `REF001 C` or `W4ABC B`); saving with the same name overwrites the existing entry, otherwise a new one is appended. You'll be asked for an optional friendly name, shown in the dropdown as e.g. `International (REF001 C)`.
- **Delete profile** (trash-can icon beside the Profile dropdown) — press and hold for a second (a red fill sweeps across the button) to remove the selected entry from the dropdown and from `config.yaml`. Releasing early or moving off the button cancels.
- **Sort** — the buttons at the top right of the panel order the dropdown by saved order, A–Z, or most recently connected.
- **Last used** — the most recent profile you connected to is stored in `last_used_reflector` and pre-selected on next launch.

Because profiles live in `config.yaml`, you can migrate them between devices by copying that file. Callsign and gateway suffix are global and apply to every profile.

## License

See [LICENSE](LICENSE).

©️ 2026 Dave Streng (N4VR)

This project is supported by me alone... Feel free to [Donate](https://www.paypal.com/donate/?hosted_button_id=J3YVE7V6F8NN2) if you're feeling generous! :)