# Church Show Sync

The language of the server that keeps a church's Church Show computers the same.

## Language

**Change**:
An edit to something computers share through the server, such as a song, a presentation, a playlist, media or a team service.
_Avoid_: Update

**Release**:
A published version of the Church Show app for one kind of computer.
_Avoid_: Update, build

**Server Version**:
A published version of this server. Not a **Release**, which is the Church Show app.
_Avoid_: Server release

**Signal**:
A notice from the server to a signed-in computer that there may be a new **Change** or **Release** to fetch. It never says what the change is.
_Avoid_: Push, notification, event

**Service Mode**:
A pause on **Releases**, turned on by an admin for a team service so no computer is offered one while it runs. **Changes** still sync.
_Avoid_: Live mode, maintenance mode

**Backup**:
A copy of the database together with every file it needs, checked and ready to restore. Only a **Lost File** may be missing from one.
_Avoid_: Snapshot, dump

**Failed Backup**:
An attempt to make a **Backup** that didn't finish or didn't pass its checks. It never replaces a backup.
_Avoid_: Partial backup, incomplete backup

**Second Copy**:
The same **Backups** kept in another folder an admin chose, meant to be on a different disk.
_Avoid_: Mirror, replica, offsite backup

**Safety Copy**:
A copy of only the database, made before a different server version first uses it. It isn't a **Backup**, because it holds no uploaded files.
_Avoid_: Snapshot, pre-update backup

**Lost File**:
An uploaded file the server should have, but that is gone or damaged in both the live data and every **Backup** folder.
_Avoid_: Missing file, orphan

**Setup Code**:
A one-time code in the server's log that proves the person making the first admin account runs the server.
_Avoid_: Token, PIN
