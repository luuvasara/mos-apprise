<img src="images/apprise.png" alt="Apprise Notifications icon" width="96" align="right">

# mos-apprise

A plugin for [MOS](https://docs.mos-official.net/), the Modular Operating System for NAS, home servers and homelabs. It sends MOS notifications (alerts, warnings, news) on to Telegram, email, ntfy, Discord, Signal, Matrix, Home Assistant and more than a hundred other services with the [Apprise](https://github.com/caronc/apprise) library ([its list of services](https://appriseit.com/services/)).

## Why this plugin

MOS 0.6.4 sends its notifications to Discord, email, Gotify, ntfy, Pushbits and providers you add yourself. If you read your messages somewhere else, for example in Telegram, Signal or Home Assistant, a warning about a failing disk waits on a page you do not open every day. This plugin was made so that warnings reach the place you already look at.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/screenshot-1-dark.png">
  <img src="images/screenshot-1.png" alt="Apprise page with three destinations (Telegram, email and ntfy), the levels each one gets, when it last sent and the last error">
</picture>

*Each place gets only the levels you give it, and a failed send says why.*

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/screenshot-2-dark.png">
  <img src="images/screenshot-2.png" alt="New destination form: the service to pick, a name, the field that service needs with where to find it, and the levels to send">
</picture>

*Each field says where its value is found; secrets are not shown again after saving.*

It works beside MOS's own notification providers and never replaces them. It opens no network port, so it cannot collide with a container. It needs no Docker and no array, so it can still report when one of them fails.

## Install

Open Settings, System Configuration, MOS Hub Settings and add [mos-templates](https://github.com/luuvasara/mos-templates), the list of our plugins and app templates: `https://github.com/luuvasara/mos-templates`. Then install "Apprise Notifications" from the hub.

To build the package yourself: `./build.sh` (needs git and Docker) writes `dist/apprise-*.deb`. `./test.sh` runs the tests.

## Use

1. Open the plugin page and press "Add a destination".
2. Pick the service. Each box says where to find its value and shows an example. Telegram, Discord, Slack, email, ntfy, Gotify, Pushover, Matrix, Signal and Home Assistant have forms. For any other service, pick "Other" and paste an [Apprise address](https://appriseit.com/services/).
3. Choose the levels: `alert` and `warning` are on; `normal` and `info` are there if you want them.
4. Save, then press "Test". The test goes the whole way a real notification goes: MOS's notification service, its log, this plugin, the service. The page shows what came back, or that the message did not get through MOS. It goes to that destination only, but it is a MOS notification of level `info`, so it is also listed by MOS and reaches any provider of MOS that takes `info`.

## How it works

- A small service reads the notification log that MOS keeps (`/var/mos/notify/notifications.json`, the file behind MOS's own list of notifications), once a second, and sends what is new. Nothing listens on the network.
- If there is no log yet, or it is gone, the service gives MOS one notification of level `info` ("checks that it can follow MOS's notifications") and looks whether it appears.
- If the log cannot be followed for 30 seconds (it does not appear, is not the list it was, or its newest entry has no `message` or `priority`, ex. after a MOS update), the plugin says so: one MOS notification of level `alert` and a notice on its page. MOS's own providers still work then.
- What is already in the log when the service first starts after a boot is not sent, and no entry older than 10 minutes.
- Each send runs Apprise once, as the user `nobody`, and exits. Nothing of Apprise stays in memory.
- A failed send is tried again after 30 seconds, 2 minutes and 10 minutes. Then MOS gets a warning, which also reaches MOS's own providers, at most once an hour per destination. That warning is never sent through this plugin.
- A redirect to another server is not followed.
- Saved secrets are not sent back to the page and are removed from answers and logs. A secret shorter than six characters is removed only where it stands as a word of its own.

## Limits

- Secrets are stored unencrypted in `/boot/optional/plugins/apprise/destinations.json`, as MOS's own provider files are.
- Waiting messages and "last sent" are kept in memory. A restart of the server or an update of the plugin loses them.
- Messages that MOS sends before the plugin has started at boot do not reach it.
- The log is MOS's own file, not a documented interface: a change to it in a later MOS would need a new version of this plugin. The plugin says when it notices one, see above.
- A server address with a path (ex. `https://example.com/ntfy`) works for Gotify and Home Assistant. For ntfy, Signal and Matrix it is refused, because Apprise would read the path as something else and send elsewhere.
- MOS's notification service reads at most 1024 bytes of a message. A longer one arrives cut and as plain text, in every provider.
- If the service of the plugin stops, nothing starts it again until the next boot or the button on the page. MOS's own providers are not affected.
- An Apprise address that names several receivers is retried as a whole if one of them fails, so the others can get a message twice.
- Attachments, and Apprise services that need extra Python packages (ex. MQTT, XMPP, encrypted Matrix rooms), are not included.

## Uninstall

Remove the plugin in MOS. That stops the service and deletes the saved destinations. MOS's providers are not touched.

## Coming from 0.1

Versions 0.1 listened on port 8971, which is also the web port of Frigate, and added a provider `mos-apprise` to MOS's notifications page. This version removes that provider at the update; no port has to be chosen. If the provider was switched off there, or let only some levels through, the destinations are switched off or lose those levels in the same way.

## Tested

In containers, with stand-in services and the `mos-notify` program of MOS 0.6.4 on amd64, including the update from the provider of 0.1.

Not yet tried: arm64, and delivery through the real outside services.

MIT licence. The package includes other software; see `/usr/share/doc/mos-apprise/copyright`.
