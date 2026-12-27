# Church Show Sync

The language of the server that keeps a church's Church Show computers the same.

## Language

**Change**:
An edit to something computers share through the server, such as a song, a presentation, a playlist, media or a team service.
_Avoid_: Update

**Release**:
A published version of the Church Show app for one kind of computer.
_Avoid_: Update, build

**Signal**:
A notice from the server to a signed-in computer that there may be a new **Change** or **Release** to fetch. It never says what the change is.
_Avoid_: Push, notification, event

**Service Mode**:
A pause on **Releases**, turned on by an admin for a team service so no computer is offered one while it runs. **Changes** still sync.
_Avoid_: Live mode, maintenance mode
