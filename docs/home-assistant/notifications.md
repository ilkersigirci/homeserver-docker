# Android notifications

Choose the [app edition](https://companion.home-assistant.io/docs/core/android-flavors/)
and set **Settings → Companion app → your server → Persistent connection**.

| Edition           | Persistent connection | Offline at home | Google push | Battery use           |
| ----------------- | --------------------- | --------------- | ----------- | --------------------- |
| Full (Play Store) | Never                 | No              | Always      | Lowest                |
| Full              | On home network only  | Yes             | Fallback    | Extra at home         |
| Minimal (F-Droid) | On home network only  | Yes             | Never       | Extra at home         |
| Minimal           | Always                | Yes             | Never       | Extra on all networks |

[Local push](https://companion.home-assistant.io/docs/notifications/notification-local/)
requires a direct connection to Home Assistant. For offline alerts at home,
configure the home Wi-Fi and a locally reachable HTTPS URL. With Minimal,
**On home network only** stops alerts when you leave home.

To enable [C222 person alerts](frigate-cameras.md#c222-person-sensor), check
the sensor and phone target in the [automation](../../configs/home-assistant/configuration.yaml),
uncomment it and reload automations. Recheck the target after switching editions.
