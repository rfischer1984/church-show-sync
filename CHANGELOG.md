# Changelog

## 0.24.0a

New:
- Added the Second Copy: the same backups in another folder, such as one on a USB or network drive. You can restore straight from it.
- Added emails to the admins when backups fail twice in a row, when they work again, when files are lost, and when a backup disk is low on space. This needs a mail server, set up under Settings.
- The server rereads every backed-up file once a week, and replaces damaged ones when it has a good copy.
- The admin page warns when backups fail, when uploaded files are lost, and when a backup disk is low on space.

Improved:
- A backup is listed only when the database and every file are copied and checked. Backups from older versions say Not Checked until the first weekly check.
- A failed backup is tried again an hour later instead of the next day.
- Extra nightly backups made on one day are removed first, so they don't push out those of older days.
- `suite-sync restore` checks every file and lists the ones it couldn't restore.

Fixed:
- `suite-sync restore` left damaged files on the server as they were, and could copy damaged files from the backup.
- A backup that couldn't copy its files was still listed, with nothing on the admin page to say it had failed.
- `suite-sync user add` could fail if the server was saving at the same moment.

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
