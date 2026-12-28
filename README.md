# mos-apprise

A plugin for [MOS](https://docs.mos-official.net/), the Modular Operating System for NAS, home servers and homelabs. It sends MOS notifications (alerts, warnings, news) on to Telegram, email, ntfy, Discord, Signal, Matrix, Home Assistant and more than a hundred other services with the [Apprise](https://github.com/caronc/apprise) library ([its list of services](https://appriseit.com/services/)).

It adds to MOS's own notification providers and never replaces them. It needs no Docker and no array, so it can still report when one of them fails.

## Install

Open Settings, System Configuration, MOS Hub Settings and add [mos-templates](https://github.com/luuvasara/mos-templates), the list of our plugins and app templates: `https://github.com/luuvasara/mos-templates`. Then install "Apprise Notifications" from the hub.

To build the package yourself: `./build.sh` (needs git and Docker) writes `dist/apprise-*.deb`. `./test.sh` runs the tests.

## Use

1. Open the plugin page and press "Add a destination".
2. Pick the service. Each box says where to find its value and shows an example. Telegram, Discord, Slack, email, ntfy, Gotify, Pushover, Matrix, Signal and Home Assistant have forms. For any other service, pick "Other" and paste an [Apprise address](https://appriseit.com/services/).
3. Choose the levels: `alert` and `warning` are on; `normal` and `info` are there if you want them.
4. Save, then press "Test". The page shows what the service answered.

## How it works

- At install the plugin adds one provider, `mos-apprise`, to MOS's notifications. It posts to a small service on `127.0.0.1:8971` that only accepts the secret in that provider.
- Each send runs Apprise once, as the user `nobody`, and exits. Nothing of Apprise stays in memory.
- A failed send is tried again after 30 seconds, 2 minutes and 10 minutes. Then MOS gets a warning, which also reaches MOS's own providers, at most once an hour per destination. That warning is never sent through this plugin.
- A redirect to another server is not followed.
- Saved secrets are not sent back to the page and are removed from answers and logs.

## Limits

- Secrets are stored unencrypted in `/boot/optional/plugins/apprise/destinations.json`, as MOS's own provider files are.
- Waiting messages and "last sent" are kept in memory. A restart of the server loses them.
- Messages that MOS sends before the plugin has started at boot do not reach it.
- MOS's notification service reads at most 1024 bytes of a message. A longer one arrives cut and as plain text, in every provider.
- If the service of the plugin stops, nothing starts it again until the next boot or the button on the page. MOS's own providers are not affected.
- An Apprise address that names several receivers is retried as a whole if one of them fails, so the others can get a message twice.
- Attachments, and Apprise services that need extra Python packages (ex. MQTT, XMPP, encrypted Matrix rooms), are not included.

## Uninstall

Remove the plugin in MOS. That removes the `mos-apprise` provider, stops the service and deletes the saved destinations. Other providers are not touched.

## Tested

In containers, with stand-in services and the `mos-notify` program of MOS 0.6.4 on amd64.

On a MOS 0.6.4 test machine (amd64): installed, used, restarted and removed. PENDING: the second lab run.

Not yet tried: arm64, and delivery through the real outside services.

MIT licence. The package includes other software; see `/usr/share/doc/mos-apprise/copyright`.
