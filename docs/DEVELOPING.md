# Developing Church Show Sync

## Layout

| Folder | What's in it |
| --- | --- |
| `cmd/suite-sync` | The program: its commands, and starting and stopping the server |
| `cmd/church-show-sync` | On Windows, what "Church Show Sync" in the Start menu runs |
| `internal/opener` | How that program opens the admin page |
| `internal/installation` | Where an installed server's things are |
| `internal/server` | The server. All SQL is in the files whose names start with `db_` |
| `web/admin` | The admin page's TypeScript, CSS and HTML |
| `internal/server/static/admin.html` | The built admin page. `npm run build:admin` writes it, so don't edit it by hand |
| `conformance` | Tests that start the real program and talk to it over HTTP, as Church Show does |

Data is stored in one SQLite database, `sync.sqlite`. Uploaded files go in `blobs/`, named by their SHA-256 hash.

The server has three direct dependencies: a SQLite driver written in Go, and Go's own `x/crypto` for password hashing and `x/sys` for what only Windows needs. Ask in an issue before you add another.

## The Rust server

The first version of this server was written in Rust and is no longer used. The Go version was written to return the same responses. Many comments mention "the Rust server", `serde_json` or a Rust function to explain an odd-looking rule, such as how a number is written.

Keep following those rules. Church Show is written in Rust and parses these responses, and stored items are compared by their exact text.

The database also has tables whose names start with `planner_`. Some hold team templates. The others belong to a separate web app and are unused here.

## What must stay compatible

Churches don't update every computer on the same day. A new server has to work with older copies of Church Show, and with a database that an older server made.

- Don't rename or remove a route or a response field. You can add new ones.
- Don't edit an existing database migration. Add a new one.
- Keep the version before able to use the data, so a church can go back. If a change can't, say so at the top of its changelog entry.
- Don't change how items are written as JSON (`serde.go`). A small difference makes unchanged items look changed on every computer.
- Don't change the signed text in `releases.go`, or the `suite-sync release v1` and `suite-sync bundle v1` labels. Installed apps check them.

## Signals

A computer can ask to be told when there's something new (`GET /v1/wait`, in `internal/server/signals.go`). If you add a route that saves something other computers show, call one of the `signal` functions there after saving. If it can sign a computer out, call `mayHaveSignedOut`. A missed signal loses nothing, because computers also check on their own.

## Local Connections

`internal/server/local_connections.go` runs a second listener, with TLS and the server's own key (`identity.go`). It has the app's routes and not the admin page's. If you add a route, register it in the group it belongs to.

Church Show works out the key's hash and the Server Code by itself, so neither can change. `TestServerCodeExample` has an example that the app's tests use too. The announcement (`announce.go`) can get new fields, but don't rename or remove one.

For tests, `SYNC_LOCAL_ANNOUNCE_TO` sends the announcement to one address instead of the whole network.

## Settings

A setting comes from the environment, or else from `server.env` in the data folder (`env_file.go`), or else it's the default. A value an admin saved on the admin page wins over all of them.

On Windows, a program that this computer's service runs has other defaults (`installed.go`): the data is in `C:\ProgramData\Church Show Sync`, the ordinary listener is on `127.0.0.1:8099`, Local Connections are on, and the server has the computer's name. Commands in a terminal have them too, so they find the same data.

## The Windows service

`suite-sync serve` runs as a service when Windows starts it as one (`service_windows.go`), and in a terminal otherwise. The service is named `ChurchShowSync`, and an installer has to make it. It logs to `logs\server.log` in the data folder, and `logs\crash.log` has what Go says about a crash. What stops it from starting is in the event log too, under Church Show Sync.

It doesn't start when ordinary users can open the data folder (`folder_rights_windows.go`).

## The Start menu's program

`Church Show Sync.exe` opens the admin page in the browser. While the server has no accounts it opens the setup page with the Setup Code after `#setup=`, and the page takes that out of the address right away. If the server isn't running, it can start it.

It's a separate program so that no black window opens. Build it like this:

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -H windowsgui" -o "Church Show Sync.exe" ./cmd/church-show-sync
```

An installed server writes the Setup Code to `setup-code.txt` in the data folder. Only administrators can read it, so the program starts itself again as one and gets the code back through a named pipe. It opens a page only when the service's own process answers, because anyone who uses the computer can run another program on that port while the server is stopped.

After you change the logo or `church-show-sync.manifest`, run `go run ./tools/windows-resources` and commit the `.syso` file.

## Tests

`go test ./...` runs everything. The tests in `conformance` build the program, start it on a free port with a temporary data folder, and remove it afterwards. Set `SERVER_BIN` to test a program you already built.

GitHub runs them on Linux and Windows. A few skip on Windows and say why. `TestWindowsService` and `TestStartMenu` make a real service, so they need an administrator, and they skip on a computer that has the server installed. In the server, use `renameFile` and `removeFile` (`files.go`) and not `os.Rename` and `os.Remove`, because a virus scanner can have a new file open for a moment.

`tools/windows/build-installer.ps1` builds the Windows installer, and `tools/windows/try-installer.ps1` installs, updates, goes back, repairs and uninstalls it. They need Windows, so GitHub runs them for branches named `try/...` and before publishing. The second one changes the computer it runs on, so don't use one that has the server.

For now it updates from the same source with a lower number. From the second Windows version on, let `windows-installer.yml` download the version before from its release.

In `installer.wxs`, never change the `UpgradeCode` or a component's `Guid`. Windows finds the older version by them. The service's name and the data folder are also in `internal/server/installed_windows.go`.

`tools/try-image.sh` tries a Docker image as a church would use it: a new server, a restart, an update from the version before and going back. GitHub runs it on every pull request.

## Publish a version

Only the maintainer can do this. `.github/workflows/publish.yml` does the work.

1. Set the version in `internal/server/lib.go` and the changelog. In `tools/build-before.sh`, name the commit of the version before.
2. Push the work to a branch named `trial/<something>`. GitHub tests it, builds the image and tries it on Intel and ARM. The image is tagged `test-<hash of the source files>`. Anyone can download it, but no instructions or servers point to it.
3. Merge the work into `main`.
4. On GitHub, draft a release with a new tag, `v` and the version, such as `v0.25.0a`. Mark it as a **Pre-release** while the server is in alpha. Choose **Publish release**.

If the merged files are exactly the ones that were tried, that same image gets the version number and `latest`. Otherwise a new one is built and tried first. The Windows installer is always built again from the merged files and tried on a clean computer, and joins the release. The last step adds `compose.yaml`. Servers tell their admins about a version only when its release has that file.

A published version number is never used again for another image. To fix one, publish a new version.

If you publish your own copy of the server, change the image name in `compose.yaml` and `publish.yml`, and both addresses at the top of `internal/server/update_check.go`.

The `Dockerfile` pins its two base images by digest. Update them when you update Go or prepare a version, with the digests from `docker buildx imagetools inspect <image>`.
