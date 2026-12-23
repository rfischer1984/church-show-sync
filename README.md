# Church Show Sync

Church Show Sync is the server that connects your church's [Church Show](https://github.com/rfischer1984/church-show) computers. Build Sunday's service on a laptop at home, and it's on the tech booth computer when you arrive.

You run it yourself, so your songs, slides and accounts stay on a computer you control. Church Show works without a server. You only need this one to use Church Show on more than one computer.

This is alpha software. Keep backups, and test an update on a weekday.

## What it does

- Keeps each person's library the same on every computer they sign in to.
- Holds Team Libraries, where several people work on the same services. It keeps earlier versions, comments and permissions.
- Shares media folders between people.
- Makes a new service each week from a team template.
- Has an admin page at `/admin` for users, teams, computers, shows, backups and storage limits.
- Backs up its database and files every night.

## Set it up with Docker

You need:

- A computer that stays on, with [Docker](https://docs.docker.com/get-started/get-docker/) and Docker Compose.
- A web address, such as `sync.example.org`, that points to that computer.
- Ports 80 and 443 open from the internet to that computer.

Use a Linux computer if you can. On a Mac or Windows computer, Docker may show the server one address for every visitor. Then 50 wrong sign-ins from anyone can stop everyone from signing in for up to 15 minutes.

Church Show only connects over HTTPS. The setup includes [Caddy](https://caddyserver.com/), which gets and renews the certificate for you.

1. Download this project and open a terminal in its folder.

2. Copy the example settings file:

   ```sh
   cp .env.example .env
   ```

3. Open `.env` and replace `sync.example.org` with your address.

4. Start the server. The first start takes a few minutes because Docker builds it.

   ```sh
   docker compose up -d --build
   ```

5. Make your admin account. The command prints a password.

   ```sh
   docker compose exec sync suite-sync user add pat@example.org "Pat Lee" --admin
   ```

6. Open `https://<your address>/admin` and sign in. Change your password under Settings.

7. Add an account for each person under Users.

If you already run a reverse proxy, remove the `caddy` service from `compose.yaml` and send your proxy to port 8099. Set `SYNC_TRUSTED_PROXIES` to your proxy's address.

If the server is behind Cloudflare, set `SYNC_BEHIND_CLOUDFLARE` to `1`. Cloudflare's free plan refuses single uploads over 100 MB.

## Connect Church Show

1. In Church Show, open Settings and choose Account.
2. Type your address in Server address, starting with `https://`.
3. Type your email and password, then sign in.

Do the same on each computer.

## Back up and restore

The server makes a backup every night and keeps the newest seven. They're stored next to the live data, so copy them to another computer too:

```sh
docker compose cp sync:/data/backups ./backups
```

A backup holds everyone's library and password hashes. Store it somewhere private.

To restore one, use its file name and then restart:

```sh
docker compose exec sync suite-sync restore /data/backups/sync-1797860000.sqlite
docker compose restart sync
```

## Update

Make a backup first. Download the new version of this project over the old folder, keep your `.env`, and run:

```sh
docker compose up -d --build
```

## Settings

Set these under `environment` in `compose.yaml`. An admin can also change the storage and backup limits on the admin page, and a value saved there wins.

| Setting | Default | What it does |
| --- | --- | --- |
| `SYNC_DATA` | `data` (`/data` in Docker) | Folder for the database and files |
| `SYNC_ADDR` | `0.0.0.0:8099` | Address and port the server listens on |
| `SYNC_TRUSTED_PROXIES` | none | Addresses or ranges of your reverse proxies, separated by commas |
| `SYNC_BEHIND_CLOUDFLARE` | off | Set to `1` when the server is behind Cloudflare |
| `SYNC_MAX_UPLOAD_MB` | `2048` | Largest file a person can upload |
| `SYNC_QUOTA_MB` | `20480` | Storage for each account. `0` means no limit |
| `SYNC_BACKUP_DIR` | `backups` in the data folder | Where nightly backups go |
| `SYNC_BACKUP_KEEP` | `7` | How many nightly backups to keep |
| `SYNC_RELEASE_KEYS` | none | Public keys allowed to sign app updates, separated by commas |

`SYNC_RELEASE_KEYS` and the admin page's Updates page are for people who build and publish their own copy of Church Show. Most churches can ignore them.

## Commands

The program is called `suite-sync`. Run it without a command to see the full list. With Docker, put `docker compose exec sync` in front.

```sh
suite-sync user list
suite-sync user reset pat@example.org
suite-sync user disable pat@example.org
suite-sync backup
```

## Get help or help out

- [Open an issue](../../issues) to report a bug or suggest a change.
- Read [CONTRIBUTING.md](CONTRIBUTING.md) before you send a change.
- Report a security problem privately. [SECURITY.md](SECURITY.md) says how.
- Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).

## License

Church Show Sync uses the [GNU Affero General Public License v3.0](LICENSE). You can use, change and share it. If you run a changed version for other people over a network, you must offer them your source code.
