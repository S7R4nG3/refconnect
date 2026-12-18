## v0.22.0 (2026-12-18)

### Feat

- **desktop**: GitHub project link in the About box
- **desktop**: copyright and QRZ link in the About box

### Fix

- **desktop**: stamp the release version into the macOS About box and Windows .exe

## v0.21.0 (2026-12-17)

### Feat

- **router**: pass the radio's own TX message through

## v0.20.1 (2026-12-15)

### Feat

- link to URF (urfd) reflectors
- **android**: keep a log file and save it to Downloads
- debug logging switch, quieter default logs, prune old log files
- **android**: move the activity log into Settings, antenna icon for Link
- **android**: Radio Check in the radio card
- **android**: link quality indicator with a tap-to-open loss graph
- **android**: rework the Link screen and add a Settings tab
- **mobile**: retry a DPlus link the reflector answers BUSY
- **internal/mobile**: first passes at an android app

### Fix

- **linkstats**: floor the Fair and Poor silence thresholds
- **linkstats**: keep past loss-graph bars fixed
- **linkstats**: don't count late keepalives as lost
- **router**: send our text message in hidden GPS blocks
- **linkstats**: keep past loss-graph bars fixed
- **linkstats**: don't count late keepalives as lost

### Refactor

- share one session core between desktop and Android

## v0.20.0 (2026-12-15)

### Feat

- **ui**: link quality indicator with a 5-minute packet loss graph

## v0.19.1 (2026-12-11)

### Fix

- **ui**: require click-and-hold to delete a profile

## v0.19.0 (2026-12-10)

### Feat

- **ui**: add Radio Check and a richer Last Heard list
- **radio**: warn when a DV Gateway radio isn't answering polls

### Fix

- **ui**: keep Last Heard callsigns out of the Message column

## v0.18.0 (2026-12-01)

### Feat

- **radio**: identify Windows Bluetooth radios and probe unidentified ports

### Fix

- **radio**: show a checkmark for MMDVM radios once they connect

## v0.17.3 (2026-11-24)

### Fix

- keep position off the air with APRS disabled; brighten locked radio text
- **ci**: skip the CI workflow for bump-only pushes to main

## v0.17.2 (2026-11-24)

### Fix

- **router**: drop RX traffic from other modules of the linked target

## v0.17.1 (2026-11-23)

### Fix

- **ci**: build Linux artifacts on Ubuntu 22.04 for the AppImage glibc floor

## v0.17.0 (2026-11-23)

### Feat

- **radio**: detect the Icom ID-52 PLUS by USB ID
- **ui**: friendly profile names, per-mode profile lists and sort buttons

### Fix

- **dplus**: skip gateway voice traffic while waiting for the login ACK

## v0.16.1 (2026-11-22)

### Fix

- **router**: re-send the RX header when a reflector stream resumes after a stall

## v0.16.0 (2026-11-22)

### Feat

- **repeaters**: link to repeater gateways as well as reflectors

### Fix

- **router**: explain why UR gateway commands don't work over links
- **dplus**: full-access links and module routing on G2 gateways
- **dplus**: accept OKRO login and detect lost links
- **protocol**: accept gateway DCS ACK, avoid Disconnect deadlock

## v0.15.0 (2026-11-13)

### Feat

- **packaging**: signed APT and DNF repositories on GitHub Pages
- real sha256sums for -bin, add .SRCINFO for AUR submit
- add .deb, .rpm, AppImage and AUR packaging

### Fix

- **packaging**: valid release workflow, glibc floor, consistent versions

## v0.14.0 (2026-10-26)

### Feat

- **ui**: choose the protocol for ports that aren't a recognised radio
- **aprs**: send position to the reflector inside voice transmissions
- **ui**: lock radio selection while connected to a reflector
- **ui**: RX indicator shows voice actually delivered to the radio
- **radio**: identify Bluetooth radios on Linux rfcomm ports
- **radio**: auto-detect radio serial ports and select the DV data port

### Fix

- **ui**: give ID-52 users the documented Terminal mode settings
- **radio**: don't treat the IC-9700's USB port as a DV Gateway port
- **ui**: point IC-705 users at the real DV Gateway settings
- **radio**: only identify the TH-D75 as a Bluetooth radio
- **router**: mix text and GPS block by block so the GPS pin survives
- **router**: stop the radio's own TX message garbling the User Message
- **ui**: make RX/TX activity indicators actually appear
- **protocol**: accept reflector headers with a wrong CRC
- **ui**: light RX indicator for any audio received from the reflector
- **radio**: don't send reflector audio to the radio mid-reconnect
- **ui**: don't report a busy port as a radio that isn't answering
- **radio**: recover the MMDVM link after Bluetooth/USB disconnects

## v0.13.1 (2026-10-23)

### Fix

- **protocol**: accept zeroed header CRC from xlxd reflectors

## v0.13.0 (2026-10-23)

### Feat

- **update**: check for new releases on launch and auto-install via setup script
- **ui**: add link to Connecting Radios wiki page below port selector

## v0.12.0 (2026-10-17)

### Feat

- **configs/refconnect.desktop**: adding desktop entry for linux distros to add app icon

### Fix

- **README.md**: use GitHub release badge and sync commitizen to v0.11.1

## v0.11.1 (2026-10-16)

### Fix

- **.github/workflows**: updating workflows to install wayland in the ubuntu CI builds

## v0.11.0 (2026-08-03)

### Fix

- **internal/protocol**: fixes to allow for proxied reflector hostnames for XLX and fully editable hostnames
- **main.go**: adding env overrides to scale UI for smaller screens

## v0.10.0 (2026-07-14)

### Fix

- **mmdvm.go**: reverting nmea parsing for kenwood - sticking to dprs
- **mmdvm.go**: updating the kenwood to always pull the GPS config from PC Output instead of solely off TX
- **app.go**: swapping to transmit position data only to APRS and not back to the reflector/ircddb
- **parser**: updated the parsed to pull out the timestamped gps data from d75
- **router.go**: updating the router to decode the NMEA position from the d75
- **mmdvm.go**: updating mmdvm frame decoding
- **aprs**: fixing aprs gps fixes from radios - need to test with D75

## v0.9.1 (2026-07-10)

## v0.9.0 (2026-05-14)

### Feat

- **ui**: adding reflector profile saving for easy selection - added dark mode toggle to ui

### Fix

- **internal/ui/app.go**: adding an RX timeout for the UI indicator to prevent UI blips when transmissions end abruptly
- **bundled.go**: adding antenna icon to executables

## v0.8.2 (2026-04-24)

### Fix

- **protocol/dcs**: fixing connection/disconnection issue

## v0.8.1 (2026-04-23)

### Fix

- **PROTOCOL.md**: updated protocol documentation and added code optimizations

## v0.8.0 (2026-04-22)

### Feat

- **internal/protocol/dcs**: init support for dcs reflectors

### Fix

- **internal/protocol/dcs**: updated the DCS protocol for full functionality - might need some optimizations later
- **internal/protocol/dcs**: dcs client is now functioning - making a few cosmetic tweaks before release

## v0.7.3 (2026-04-17)

### Fix

- **internal/ui**: resolving a bunch of ui errors in logs

## v0.7.2 (2026-04-17)

### Fix

- **logging**: Addinga  fix for the log pruning that was nuking logs right after they were created

## v0.7.1 (2026-04-17)

### Fix

- **internal/**: some windows launch performance fixes

## v0.7.0 (2026-04-17)

### Feat

- **cz**: adding commitizen for versioning

## v0.6.1 (2026-04-16)

### Fix

- **aprs**: moving aprs toggle

## v0.6.0 (2026-04-16)

### Fix

- **wakelock**: adding a screen wakelock to prevent machines from falling asleep and losing connection

## v0.5.0 (2026-04-16)

### Feat

- **bluetooth**: adding bluetooth capabilities for linux

### Fix

- **internal/**: updating port selection dropdown to remove bluetooth devices - reverting to using serial devices once bluetooth is connected

## v0.4.1 (2026-04-15)

### Feat

- **docs**: updating documentation and simplifying config files

### Fix

- **README.md**: refreshing readme
- **README.md**: updating readme screenshot
- **.github/dependabot.yml**: udpating dependabot configurations

## v0.4.0 (2026-04-14)

### Feat

- **internal.**: TH-D75 support via USB-C - fixes for XRF/XLX reflectors - couple UI fixes

### Fix

- **Makefile**: updating test entrypoint for simpler logging

## v0.3.0 (2026-04-09)

### Feat

- **ui**: updating a bunch of UI elements for simplicity - updated documentation - added simple install scripts

## v0.2.1 (2026-04-09)

### Fix

- **README.md**: few more docs updates - adding a stub for a simple sh script for a one-liner install

## v0.2.0 (2026-04-09)

### Fix

- **internal**: fixed the connection to the radio - confirmed on REF reflector, working on other types

## v0.1.3 (2026-03-27)

### Fix

- **client.go**: fixing formatting error
- **release.yml**: adding signing to the macos package

## v0.1.2 (2026-03-27)

### Fix

- **release.yml**: still tweaking macos cicd pipeline

## v0.1.1 (2026-03-27)

### Fix

- **release.yml**: updating release jobs to build with latest macos

## v0.1.0 (2026-03-26)

### Feat

- **init**: repo init

### Fix

- **.gitignore**: adding ds store files to gitignore
- **internal/**: making some performance tweaks
