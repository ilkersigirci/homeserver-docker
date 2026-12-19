# Bambuddy and OrcaSlicer

[Bambuddy](../../apps/bambuddy.yml) on the NAS manages printers and print
history. Its **Slice** action uses the [OrcaSlicer API](../../apps/orca-slicer-api.yml)
on Titan. In **Settings → Workflow → Slicer & Pipelines**, select OrcaSlicer,
enable **Use Slicer API** and leave the sidecar URL blank so Compose supplies
the endpoint. If the API is unreachable, check it from the NAS. Titan's
Traefik only accepts the source address configured for Bambuddy.

Provision the NAS address in Vaultwarden using
[Titan’s mappings](../../ansible/host_vars/titan.yml), then
[sync the environment and apply Compose](../RUNNING.md#deploy-from-coding).

For Pocket ID sign-in, register the NAS origin followed by
`/api/v1/auth/oidc/callback` on the existing Bambuddy client. Set Bambuddy’s
external URL to the same origin. This setting travels with the database
when moving hosts. Test the login in a private window before removing a
previous callback.

The [OrcaSlicer desktop](../../apps/orcaslicer.yml) on Titan is a shared
browser session with its own presets. Select your printer and nozzle in
the setup wizard.

Use the desktop for interactive model preparation and previews. Export a
project and upload it to Bambuddy for slicing, or export a sliced plate to
keep the desktop settings. **Open in Slicer** launches an application on
the browser's device. It cannot open the remote desktop.

If Titan is offline, printer management remains available on the NAS.
To slice elsewhere, disable **Use Slicer API** and use a local slicer.
