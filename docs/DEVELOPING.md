# Developing Church Show Sync

## Layout

| Folder | What's in it |
| --- | --- |
| `cmd/suite-sync` | The program: its commands, and starting and stopping the server |
| `internal/server` | The server. All SQL is in the files whose names start with `db_` |
| `web/admin` | The admin page's TypeScript, CSS and HTML |
| `internal/server/static/admin.html` | The built admin page. `npm run build:admin` writes it, so don't edit it by hand |
| `conformance` | Tests that start the real program and talk to it over HTTP, as Church Show does |

Data is stored in one SQLite database, `sync.sqlite`. Uploaded files go in `blobs/`, named by their SHA-256 hash.

The server has two direct dependencies: a SQLite driver written in Go, and Go's own `x/crypto` for password hashing. Ask in an issue before you add another.

## The Rust server

The first version of this server was written in Rust, and it's no longer used. The Go version was written to give the same answers. Many comments mention "the Rust server", `serde_json` or a Rust function to explain a rule that may look odd, such as how a number is written.

Those rules still matter. Church Show is written in Rust and reads these answers, and stored items are compared by their exact text.

The database also has tables whose names start with `planner_`. Some hold team templates. The others belong to a separate web app and are unused here.

## What must stay compatible

Churches don't update every computer on the same day. A new server has to work with older copies of Church Show, and with a database that an older server made.

- Don't rename or remove a route or a field in an answer. You can add new ones.
- Don't edit an existing database migration. Add a new one.
- Don't change how items are written as JSON (`serde.go`). A small difference makes unchanged items look changed on every computer.
- Don't change the signed text in `releases.go`, or the `suite-sync release v1` and `suite-sync bundle v1` labels. Installed apps check them.

## Signals

A computer can ask to be told when there's something new (`GET /v1/wait`, in `internal/server/signals.go`). If you add a route that saves something other computers show, call one of the `signal` functions there after saving. If it can sign a computer out, call `mayHaveSignedOut`. A missed signal isn't lost work, because computers also check on their own.

## Tests

`go test ./...` runs everything. The tests in `conformance` build the program, start it on a free port with a temporary data folder, and remove it afterwards. Set `SERVER_BIN` to test a program you already built.
