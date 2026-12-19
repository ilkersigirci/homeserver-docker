# Frigate cameras in Home Assistant

In Home Assistant, open **Devices → Camera** and select the camera's main
stream. Choose **Start 2-way audio call** in the card menu and unmute the
microphone. Talkback requires HTTPS and microphone permission in the browser
or Companion app. The [Frigate UI](../../apps/frigate.yml) also offers live
view and pan/tilt controls.

## Camera setup

Reserve each camera's [configured address](../../configs/frigate/rpi0/config.yml)
in DHCP. Use URL-safe credentials for both camera accounts.

- **Reolink E1 Pro** — Enable RTSP and ONVIF and set the substream to 4 fps,
  the camera's minimum.
- **Tapo C222** — In the Tapo app, open **Device Settings → Advanced Settings
  → Camera Account** and create a [local login](https://www.tp-link.com/us/support/faq/2680/).
  Set **Video & Display → Frame Rate** to 25 fps. After setup, you can block
  the camera's internet access at the router while allowing LAN access.

Set up [camera time](../frigate/README.md#camera-time) for each camera.
Save credentials in the [vault](../../ansible/host_vars/rpi0.yml) and
[redeploy](../RUNNING.md#deploy-from-coding) whenever they change.

## Home Assistant setup

In Home Assistant, add **MQTT** using the
[local broker](../../compose/fragments/mosquitto/rpi0.yml). Install **Frigate**
and **Advanced Camera Card** from **Settings → Marketplace**, then add the
**Frigate** integration using the loopback API address in the
[Compose overlay](../../compose/fragments/frigate/rpi0.yml).

Keep the Frigate configuration directory and file group-writable. Stop
Frigate before backing up the directory because it also holds the database.

## C222 person sensor

Enable **Person Detection** in Tapo. In Home Assistant, add
[ONVIF](https://www.home-assistant.io/integrations/onvif/) using the camera
account and the [configured host and port](../../configs/frigate/rpi0/config.yml).
Walk past the camera once to create the person sensor. Home Assistant receives
events directly from the camera. Frigate supplies the live view. See
[Notifications](notifications.md) to enable phone alerts.

## Troubleshooting

- **Missing camera** — Reload the Frigate integration, check the entity IDs
  against the [dashboard](../../configs/home-assistant/dashboards/smart-devices.yaml)
  and refresh it.
- **Tapo substream works but main video and talkback fail** — The substream
  uses the camera account. [Native Tapo streaming](https://go2rtc.org/internal/tapo/)
  uses a digest of the TP-Link ID password. If the passwords diverge, update
  the [environment template](../../ansible/roles/homeserver_rbw_env/templates/compose.env.j2)
  to derive the digest from the TP-Link ID password. Treat it as a credential.
- **Reolink stream drops** — Try [HTTP-FLV](https://docs.frigate.video/configuration/camera_specific/)
  for video and keep RTSP for talkback.

To test a restream on the Home Assistant host, use the local RTSP URL from
the Frigate config. For the main stream, use its live view stream name.

```bash
docker exec home-assistant ffprobe -v error -rtsp_transport tcp \
  -show_entries stream=codec_type,codec_name -of compact '<local RTSP URL>'
```
