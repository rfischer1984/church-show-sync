# Contributing

You don't need to write code to help. A clear bug report or a correction to the setup guide is useful too.

## Report a bug or suggest a change

Open an issue and pick the form that fits. Leave out passwords, people's names, email addresses and your server's address.

Don't open an issue for a security problem. Follow [SECURITY.md](SECURITY.md).

## Send a change

Open an issue before you start on anything larger than a small fix. The maintainer can then tell you whether it fits the project before you spend time on it.

1. Fork this repository on GitHub. A fork is your own copy.
2. Make a branch in your fork.
3. Make your change. Keep one pull request to one subject.
4. Add a test when you change how the server behaves.
5. Run the checks below.
6. Add a line to the top section of `CHANGELOG.md` if people who run the server would notice the change.
7. Open a pull request and fill in the form.

GitHub runs the tests on every pull request. The maintainer reviews the change and may ask for edits. Only the maintainer can merge it.

## Run it on your computer

You need [Go](https://go.dev/dl/) 1.27 or newer.

```sh
go build -o suite-sync ./cmd/suite-sync
SYNC_ADDR=127.0.0.1:18099 SYNC_UPDATE_CHECK=0 ./suite-sync serve
```

Open `http://127.0.0.1:18099/admin` and make an admin with the Setup Code that the server printed. The server keeps its data in a folder named `data`. Use made-up accounts, never a copy of your church's data.

## Checks

```sh
gofmt -l .
go vet ./...
go test ./...
```

`gofmt` prints nothing when the formatting is right.

If you change the admin page in `web/admin`, you also need [Node.js](https://nodejs.org/). Build the page and commit the result:

```sh
npm ci
npm run build:admin
```

To run your own code in Docker instead, with the same `.env` as in the README:

```sh
docker compose -f compose.yaml -f compose.build.yaml up -d --build
```

[docs/DEVELOPING.md](docs/DEVELOPING.md) explains how the code is laid out and what must stay compatible.

## AI tools

You can use AI tools. You are responsible for what you send, so read it, test it and be ready to explain it.

## License

You keep the copyright to your work. By sending a change, you agree to share it under this project's license, the [GNU AGPL v3.0](LICENSE). Only send work that you have the right to share.
