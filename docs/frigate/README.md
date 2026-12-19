# Frigate

The host's [Compose overlay](../../compose/fragments/frigate/) selects the
[camera configuration](../../configs/frigate/). For live view and talkback,
see [Frigate cameras in Home Assistant](../home-assistant/frigate-cameras.md).

Before shortening [retention](https://docs.frigate.video/configuration/record/),
export anything important from History. Cleanup also evaluates existing
recordings. Changing the policy back cannot restore expired video.

## Camera time

Frigate uses the host clock for History. The timestamp in the video comes
from the camera. When adding a camera or changing its address, update the
[Chrony allow list in Ansible](https://github.com/ilkersigirci/ansible-automations/blob/main/docs/ANSIBLE_CHEATSHEET.md#camera-time).

During setup or after a factory reset, set the camera's NTP server to the
local time server's static LAN address so it can sync without DNS.

- **Reolink E1 Pro and Tapo C222** — Set the server and select NTP time mode
  through ONVIF. After reconnecting, the C222 can take several minutes to sync.
- **Tiandy** — Open **Configuration → System → System → Time** in the
  [camera interface](https://en.tiandy.com/ueditor/php/upload/file/20230905/1693880396360107.pdf).
  Choose the UTC+03 entry for Istanbul, disable daylight saving and set
  **Time Interval** to one minute so the camera retries soon after a power cut.

For power cuts or timestamps that disagree with History, see
[camera clock troubleshooting](https://github.com/ilkersigirci/ansible-automations/blob/main/docs/ANSIBLE_CHEATSHEET.md#camera-clock-troubleshooting).

## Check coverage

1. Clean and shelter the lens, check for webs and water, and aim infrared
    lighting away from reflective surfaces. Verify the view in daylight and
    after dark.
2. In Frigate's Debug view, enable motion boxes, object boxes and zones. Walk
    every entrance both ways, including beside a parked vehicle and at the
    edges of the picture. Repeat with two people together. Check playback in
    History, including the approach and exit.
3. If a person is missed, check for motion first, then a tracked box, then
    which [zone](https://docs.frigate.video/configuration/zones/) contains
    the bottom center of that box. Check Detections for an approach that
    failed the alert filter. Loosen that zone's filter if needed. Recheck
    boundaries after moving a camera.
4. If faces are too small or blurred, improve lighting and camera angle at the
    entrance. Check the detection stream itself. Raising recording quality
    cannot improve [face recognition](https://docs.frigate.video/configuration/face_recognition/).

## Recover an incident

Check Alerts, Detections and the Motion timeline in History on every camera
covering the approach and exit. Motion can include rain and activity the
detector could not identify. Review it promptly because it expires first.
Quiet gaps outside event windows can be missing. Audio accompanies saved
video, so sound alone does not ensure a recording.

Export the relevant time range from History while the footage is available.
Play the export with audio and keep a copy off the recorder. After a camera
reconnect, sound may begin before the first video keyframe. If the gap is
long, check the camera's keyframe interval in its encoder settings.

## Face recognition and privacy

With permission, enroll household members in Frigate's **Face Library** using
clear photos from different angles. Keep names and photos outside Git.
Recognizing someone leaves recording enabled because an unidentified visitor
can appear in the same [review item](https://docs.frigate.video/configuration/review/).

Restrict direct access to the [published services](../../apps/frigate.yml)
to trusted clients. The reverse proxy cannot protect connections that bypass
it. Review thumbnails, previews, enrolled faces and previously retained MQTT
images separately when checking privacy.
