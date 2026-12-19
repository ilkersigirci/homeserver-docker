# Home Assistant on rpi0

See also [Frigate cameras](frigate-cameras.md), [Notifications](notifications.md)
and [Computer power](computer-power.md).

## Dashboards

Edit the YAML dashboards in `configs/home-assistant/dashboards/`, then use
**⋮ → Refresh** on the dashboard. Card resources register themselves. The Map
dashboard is managed in the UI.

Reference entities by readable IDs such as `switch.nas`, set in
**Settings → Devices & services → Entities**. When replacing a device, give the
replacement the same IDs. Keep unique IDs, MAC addresses and serials out of
tracked YAML; they belong in HA's registry or the vault.

Name devices in HA, such as `Printer` or `Kitchen plug`. HA shows each entity as
its device name followed by the entity name, so most cards need no `name:`. Set
`name:` in a dashboard only for different wording.

## Marketplace projects

Install each project once in **Settings → Marketplace**. Add its update entity,
release tag and GitHub repository alongside the other projects in
[`configuration.yaml`](../../configs/home-assistant/configuration.yaml).
After merging a Renovate PR, pull `main` on rpi0. To apply the pins immediately,
run **Apply Marketplace versions** under **Settings → Automations & scenes**.
Restart Home Assistant if Marketplace requests it. If you upgrade through the UI,
update the pin in Git too.

HA installs the projects' Python requirements inside the container. They are
reinstalled after every image update, so that first start needs internet access.

## Backup and new installation

Include the SQLite database in HA backups. For a manual backup or restore, stop
HA and copy the whole `configs/home-assistant/` directory with `sudo`, because HA
writes root-owned files.

A new installation needs the host's `.env` and the
[SSH files](computer-power.md#ssh-files). During onboarding, the printer device ID
and Glance's access token can stay empty in the local `.env`. Install the
Marketplace projects and **OpenID Connect**, set up each integration under
**Settings → Devices & services**, pair the devices, and assign the entity IDs
the YAML uses. Save a long-lived access token for Glance in the vault.

Add [BamBuddy](https://github.com/Spegeli/hacs_bambuddy) as a custom integration
repository in Marketplace. Connect it to the NAS with a printer-scoped API key
with **Read Status**, **Control Printer** and **Manage Maintenance**. Save the
printer device ID from its Home Assistant device page in the vault before the
next Ansible environment sync. The card finds the AMS through the printer.
