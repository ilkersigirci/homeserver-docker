# Frigate cameras on rpi0

Open **Devices → Camera** in Home Assistant for the Reolink E1 Pro. Open the
card menu, select **Start 2-way audio call**, then unmute the microphone in the
call controls. Use HTTPS and grant the browser or Companion app microphone
access. The Frigate UI at `https://kamera.<your-domain>` also has live view,
PTZ and talkback.

Frigate's bundled go2rtc connects to the camera on demand. The main RTSP stream
carries the talkback channel, and go2rtc adds Opus audio for WebRTC. Frigate
reads the substream at 1 fps for camera snapshots. Object and motion detection,
recording, snapshots and Birdseye are off on the Pi.
[Pi camera configuration](../../configs/frigate/rpi0/config.yml)

## Installation and recovery

1. Enable RTSP and ONVIF on the E1 Pro and set its substream to 4 fps, the
    camera's minimum. Ansible renders the local camera account from the vault
    item `reolink.camera` into the Pi's `.env`.
    Use URL-safe credentials and run `just ansible-deploy --limit rpi0 --tags env,compose`
    after rotating them.
2. Start the broker and Frigate with the Pi's environment.

    ```bash
    docker compose -f compose/rpi0.yml --env-file .env --env-file compose/profiles.env up -d mosquitto frigate
    ```

3. In Home Assistant, add **MQTT** with broker `127.0.0.1`, port `1883` and no
    credentials.
4. Install **Frigate** and **Advanced Camera Card** from **Settings → Marketplace**.
    Under **Settings → Devices & services**, add **Frigate** with
    `http://127.0.0.1:5000`. The dashboard uses its `camera.e1pro` entity.
    [Camera dashboard](../../configs/home-assistant/dashboards/smart-devices.yaml)

Frigate keeps its database in `configs/frigate/rpi0/`. Keep the directory and
`config.yml` writable by the repository group (`PGID`). Stop Frigate before
backing up the directory.

## Access

Frigate's login is disabled, and every UI session has the `admin` role.
Tinyauth protects `kamera.<your-domain>` and lets LAN and Tailscale clients
through. Traefik reaches Frigate over the Docker network. The unauthenticated
API (5000), RTSP restream (8554) and MQTT broker (1883) listen on the Pi's
loopback for Home Assistant. WebRTC media uses TCP and UDP port 8555, with the
LAN and Tailscale addresses as candidates.
[Pi overlays](../../compose/fragments/frigate/rpi0.yml)

To check the restream on the Pi:

```bash
docker exec home-assistant ffprobe -v error -rtsp_transport tcp \
  -show_entries stream=codec_type,codec_name -of compact rtsp://127.0.0.1:8554/e1pro
```

If the card shows no live view or call button, check that `camera.e1pro` is
available. After changing Frigate's MQTT settings, reload the Frigate
integration.

If the Reolink RTSP stream drops, use the HTTP-FLV source from
[Frigate's Reolink guide](https://docs.frigate.video/configuration/camera_specific/)
for video and keep the RTSP source for talkback.

## Adding a Tapo

Enable local streaming and create a camera account in the Tapo app. Add its
credentials to the vault and pass them to Frigate. Add the camera's main and sub
streams under `go2rtc.streams` and a matching entry under `cameras` in the Pi
config, with the substream as the `detect` input. Check the model's talkback
support before using the microphone, then add its Frigate camera entity to the
card. [Frigate camera-specific configuration](https://docs.frigate.video/configuration/camera_specific/)
