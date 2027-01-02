# Changelog

## 2027.102.1

- The page and the README say that an update of the plugin, like a restart of the server, empties the waiting messages and the "last sent" time.

## 2027.101.1

- When the plugin is installed over itself, the running service is replaced by the one of the new version.
- The package takes its homepage, author and support link from the hub entry.

## 2026.1231.2

- Words in tinted boxes and chips are written in the text colour, so that they can be read in the light theme too (orange on light orange was 2.1:1). The tint and the icon keep the colour.
- The Plugins page shows the plugin's picture, the one the hub shows, instead of a one-colour symbol.

## 2026.1230.1

- No port: the service reads MOS's notification log instead of being posted to on 127.0.0.1:8971. That port is Frigate's web port: while the plugin held it, Docker could not publish it for a container.
- The provider `mos-apprise` of 0.1 is removed from MOS's notifications page at the update; what was switched off or filtered there stays so.
- A start that fails is told as a MOS notification with the reason, and the page shows it.
- A notification log that is missing or in another form is told as a MOS notification and on the page, instead of nothing being sent in silence.
- "Test" goes through MOS's notification service and log, so it proves the whole path.
- Secrets are removed before an answer is shortened, so no part of one is left at the cut; short secrets in an "Other" address are removed too.
- A destination switched off or changed while a message waits is read again before the send; messages are kept while the saved destinations cannot be read.
- ntfy, Signal and Matrix refuse a server address with a path instead of sending elsewhere.

## 0.1.1

- Help buttons: the explanation now shows when the button is reached with the keyboard; Tab goes on and Escape closes it.
- Help buttons on touch screens: a tap elsewhere now closes the explanation also in WebKit, the engine of Safari.
- Help buttons: a mouse on a touch screen now gets the explanation when it moves over the button.

## 0.1.0

- First version.
