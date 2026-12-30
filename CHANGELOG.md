# Changelog

## 2026.1230.1

- No port: the service reads MOS's notification log instead of being posted to on 127.0.0.1:8971. That port is Frigate's web port: with Frigate running the setup failed, and after a restart Frigate could not have started.
- The provider `mos-apprise` of 0.1 is removed from MOS's notifications page at the update; what was switched off or filtered there stays so.
- A start that fails is told as a MOS notification with the reason, and the page shows it.

## 0.1.1

- Help buttons: the explanation now shows when the button is reached with the keyboard; Tab goes on and Escape closes it.
- Help buttons on touch screens: a tap elsewhere now closes the explanation also in WebKit, the engine of Safari.
- Help buttons: a mouse on a touch screen now gets the explanation when it moves over the button.

## 0.1.0

- First version.
