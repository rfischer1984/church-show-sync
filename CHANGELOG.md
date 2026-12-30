# Changelog

## 0.27.0a

You can go back to 0.26.0a without losing anything.

New:
- Added an installer for Windows. The server runs in the background and starts with the computer, and needs no Docker and no web address. The README says how to install it, and how to move from Docker.
- "Church Show Sync" in the Windows Start menu opens the admin page, and the first time the setup page with the Setup Code filled in.
- On Windows, the admin page says when the computer is set to sleep, or when its network keeps other computers out.
- Settings can be in a file named `server.env` in the data folder.
- On Windows, the Second Copy can sign in to a shared folder with a name and password.

Fixed:
- Every backup, restore and Safety Copy failed when the server ran on Windows.

## 0.26.0a

You can go back to 0.25.1a without losing anything. Local Connections then stop, and computers use the web address.

New:
- Added Local Connections: encrypted connections on your own network, without a web address. They're off until you turn them on under Settings or in the setup file. They need Church Show 0.91.0 or newer.
- A server on your own computer or network can announce itself, so Church Show can list it by name.
- The Server Code on the admin page shows that a computer is talking to the right server.
- You can run a server without a web address, for computers on one network.

Improved:
- A sign-in request that never finishes is ended after 30 seconds.

Fixed:
- A server that was stopped right after it sent an email about backups could send the same email again after the next start.

## 0.25.1a

Servers on 0.25.0a can't tell you about this version. Update them once by hand, as the README says.

Fixed:
- The admin page didn't announce a version that was marked as a pre-release on GitHub, and all alpha versions are.
- The README's link to `compose.yaml` stopped working when the newest version was marked as a pre-release.

## 0.25.0a

You can go back to 0.24.0a without losing anything. It has no published image, so you build it from source, as the README explains. If you go back to 0.24.0a and then update to 0.25.0a again, the second update makes no new Safety Copy, so make a backup first.

New:
- Added a published Docker image for Intel, AMD and ARM computers. Setup needs one downloaded file, and updates no longer build from source. The README says how to change over and keep your data.
- Added a setup page that makes the first admin in the browser, with a Setup Code from the server's log.
- The server makes a Safety Copy of its database before a different version uses it, and keeps the newest two. If it can't, it doesn't start and changes nothing. The admin page lists them, and `suite-sync restore` accepts them.
- The admin page says when a newer version of the server is out. Turn this off under Settings if you don't want the server to ask GitHub once a day.

Improved:
- The Docker image has no shell, but `docker compose exec sync suite-sync` works as before.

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
