# Home Assistant on rpi0

Edit sidebar dashboards in `configs/home-assistant/dashboards/` and use
**⋮ → Refresh** on the dashboard. Home Assistant registers their URLs in
`configuration.yaml`. Home Assistant and the integrations register card resources
automatically. Home Assistant manages the Map dashboard in its UI.

Install custom integrations and cards from **Settings → Marketplace**. For a
specific release, use **⋮ → Install another version** on the project page.
To roll out an upgrade, change its version in
[`configuration.yaml`](../../configs/home-assistant/configuration.yaml), reload
**Scripts** under **Settings → Tools → YAML**, then run **Update Marketplace
projects** under **Settings → Automations & scenes → Scripts**. It applies
`update.install` to available projects running an older version.
Home Assistant installs the projects' Python requirements into the container.
They are reinstalled after every image update, so that first start needs
internet access.

| Dashboard | URL | Custom cards or integrations used for its controls |
| --- | --- | --- |
| Home | `/dashboard-main` | The overview uses native cards. |
| Devices | `/dashboard-smart-devices` | Advanced Camera Card and Frigate for camera live view and talkback, Bambu Lab for print status and AMS, Xiaomi Miot for the purifier. |
| Vacuum | `/dashboard-dreame` | Dreame Vacuum and its map card provide live room selection. Xiaomi Vacuum Map Card handles zones and points. |
| TV | `/dashboard-tv` | Firemote for the Mi Box remote. |

Use readable entity IDs in dashboard YAML, such as `switch.nas`. Set the ID
in **Settings → Devices & services → Entities**. When replacing a device, assign
its dashboard IDs to the replacement. Keep the integration's unique IDs, raw MAC
addresses and serials in Home Assistant's registry.

| Bitwarden item | Values used by the smart home services on rpi0 |
| --- | --- |
| `homeassistant.home` | `HA_BAMBU_PRINTER_DEVICE_ID` and `HA_BAMBU_AMS_DEVICE_ID`. The Bambu cards and unload action use the HA device registry. |
| `Homeserver.devices` | `DESKTOP_MACHINE_IP`, `DESKTOP_MACHINE_MAC`, `NAS_MACHINE_IP` and `NAS_MACHINE_MAC` address the computers for Wake on LAN, ping and SSH. |
| `reolink.camera` | The built-in username and password supply `REOLINK_USER` and `REOLINK_PASSWORD` for Frigate's go2rtc streams. |

For recovery, include the SQLite database in Home Assistant backups. For a manual
backup or restore, stop Home Assistant and copy the entire `configs/home-assistant/`
directory with `sudo`, because Home Assistant runs as root and writes root-owned
files. It holds the registry, custom integrations and cards, and Recorder
history in `home-assistant_v2.db` and its journal files.

Start a new installation with the host's `.env` and the SSH directory described
in [Computer power](computer-power.md).

```bash
docker compose -f compose/rpi0.yml --env-file .env --profile home-assistant up -d home-assistant
```

With a new HA registry, the two Bambu IDs and Glance's `HASS_API_KEY` can be
empty in the local `.env` during onboarding. Install the projects listed above
and **OpenID Connect** for single sign-on. Complete each integration's setup in
**Settings → Devices & services**, pair the devices, and assign the entity IDs
used in the YAML.
Save the new printer and AMS device IDs and a Home Assistant long-lived access
token for Glance in `homeassistant.home` before running the regular Ansible
environment sync.

For Frigate, MQTT, camera credentials and talkback, see the [camera setup](reolink-camera.md).
For the computer power switches, see [Computer power](computer-power.md).
