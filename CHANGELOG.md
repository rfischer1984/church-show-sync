# Changelog

## 0.23.0a

New:
- Added instant signals. A signed-in computer can ask to be told as soon as there's something new, instead of finding out at its next check. This needs a version of Church Show that uses signals. Older versions work as before.
- The update check now says when Service Mode is holding updates back.

Improved:
- The server doesn't wait for listening computers when it stops.

## 0.22.2a

First public version.

New:
- Added a Docker setup that includes HTTPS.
- Added guides for setting up the server and for contributing.
- The Docker setup handles IPv6, so sign-in limits count each IPv6 visitor separately.

Improved:
- Messages now say Church Show Sync or the sync server in place of SuiteSpot, the server's old name.
