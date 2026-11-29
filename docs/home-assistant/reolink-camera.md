# Frigate camera on rpi0

Open **Devices → Camera** in Home Assistant for the Reolink E1 Pro. For two-way
audio, open the card menu, select **Start 2-way audio call**, then unmute the
microphone in the call controls. This needs HTTPS and microphone access in the
browser or Companion app. The Frigate UI at `https://kamera.<your-domain>` also
has live view, PTZ and talkback. The Pi does live view and talkback only; see
its [config](../../configs/frigate/rpi0/config.yml) and
[Compose overlay](../../compose/fragments/frigate/rpi0.yml).

## Installation and recovery

1. On the E1 Pro, enable RTSP and ONVIF and set the substream to 4 fps, the
    camera's minimum. Use URL-safe credentials for its camera account, and run
    `just ansible-deploy --limit rpi0 --tags env,compose` after rotating them.
2. Start `mosquitto` and `frigate`.
3. In Home Assistant, add **MQTT** with broker `127.0.0.1`, port `1883` and no
    credentials.
4. Install **Frigate** and **Advanced Camera Card** from **Settings → Marketplace**,
    then add the **Frigate** integration with `http://127.0.0.1:5000`.

Frigate keeps its database in `configs/frigate/rpi0/`. Keep the directory and
`config.yml` writable by the repository group (`PGID`), and stop Frigate before
backing up the directory.

## Troubleshooting

Check the restream on the Pi:

```bash
docker exec home-assistant ffprobe -v error -rtsp_transport tcp \
  -show_entries stream=codec_type,codec_name -of compact rtsp://127.0.0.1:8554/e1pro
```

If the card shows no live view or call button, check that `camera.e1pro` is
available. After changing Frigate's MQTT settings, reload the Frigate
integration.

If the Reolink RTSP stream drops, use the HTTP-FLV source from
[Frigate's Reolink guide](https://docs.frigate.video/configuration/camera_specific/)
for video, and keep the RTSP source for talkback.

## Adding a Tapo

Enable local streaming and create a camera account in the Tapo app. Add its
credentials to the vault and pass them to Frigate. Add its streams and camera
following the E1 Pro entries in the Pi config, with the substream as the
`detect` input. Check the model's talkback support before using the microphone,
then add its Frigate camera entity to the card.
[Frigate camera-specific configuration](https://docs.frigate.video/configuration/camera_specific/)
