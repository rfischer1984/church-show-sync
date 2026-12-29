# Church Show Sync

Church Show Sync is the server that connects your church's Church Show computers. Build Sunday's service on a laptop at home, and it's on the tech booth computer when you arrive.

You run it yourself, so your songs, slides and accounts stay on a computer you control. Church Show works without a server. You only need this one to use Church Show on more than one computer.

This is alpha software. Keep backups, and test an update on a weekday.

## What it does

- Keeps each person's library the same on every computer they sign in to.
- Holds Team Libraries, where several people work on the same services. It keeps earlier versions, comments and permissions.
- Shares media folders between people.
- Makes a new service each week from a team template.
- Has an admin page at `/admin` for users, teams, computers, shows, backups and storage limits.
- Backs up its database and files every night, checks each backup, and can keep a Second Copy on another drive.
- Emails the admins if backups fail, when you set up a mail server.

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

The server makes a backup every night and keeps the newest seven. If it makes extra ones on the same day, those are removed first. It lists a backup only when the database and every uploaded file are copied and checked. A failed one is tried again every hour, and the admin page shows why it failed. Once a week the server rereads every backed-up file to find damage.

Backups are stored next to the live data, so keep a Second Copy on another disk too.

A backup holds everyone's library and password hashes. Store it somewhere private.

### Keep a Second Copy on another drive

1. Connect a USB or network drive to the server, and make a folder on it, such as `/mnt/usb/church-show`.

2. Let the server write to the folder. In Docker it runs as user 10001:

   ```sh
   sudo chown 10001 /mnt/usb/church-show
   ```

   Some drives, such as ones formatted as exFAT, don't support `chown`. Mount those with the option `uid=10001`.

3. In `compose.yaml`, add the folder under the `volumes` of `sync`:

   ```yaml
       volumes:
         - sync_data:/data
         - /mnt/usb/church-show:/second-copy
   ```

4. Run `docker compose up -d`.

5. On the admin page, open Settings. Under Second Copy, type `/second-copy` and choose **Use This Folder**.

The server puts a small marker file in the folder. If the drive isn't connected, the marker isn't there, so the server writes nothing and shows a warning. After you connect the drive again, run `docker compose restart sync`.

### Get an email when backups fail

On the admin page, open Settings and fill in Email with your mail server's details. Then choose **Send Test Email**. Every admin gets an email when backups fail twice in a row, when they work again, when files are lost, and when a backup disk is low on space.

Use a mail account made just for this, because the server has to store its password.

- **Gmail:** turn on 2-Step Verification and use an app password. The mail server is `smtp.gmail.com`, port 587, with STARTTLS.
- **Microsoft 365:** use a different mail service if you can. Microsoft [begins turning off password sign-in for sending mail](https://techcommunity.microsoft.com/blog/exchange/updated-exchange-online-smtp-auth-basic-authentication-deprecation-timeline/4489835) in early 2027, and this server can't use the newer kind of sign-in.

### Restore a backup

Use the backup's file name, and then restart:

```sh
docker compose exec sync suite-sync restore /data/backups/sync-1797860000.sqlite
docker compose restart sync
```

To restore from the Second Copy, use its folder instead, such as `/second-copy/sync-1797860000.sqlite`. This also works on a new server.

The command checks every file. It replaces missing and damaged files on the server with good copies from the backup, and lists any it couldn't restore.

The mail password isn't in backups, so on a new server type it again under Email.

## Update

Make a backup first. Download the new version of this project over the old folder, keep your `.env`, and run:

```sh
docker compose up -d --build
```

## Settings

Set these under `environment` in `compose.yaml`. An admin can also change the storage and backup limits and the Second Copy folder on the admin page, and a value saved there wins.

| Setting | Default | What it does |
| --- | --- | --- |
| `SYNC_DATA` | `data` (`/data` in Docker) | Folder for the database and files |
| `SYNC_ADDR` | `0.0.0.0:8099` | Address and port the server listens on |
| `SYNC_TRUSTED_PROXIES` | none | Addresses or ranges of your reverse proxies, separated by commas |
| `SYNC_BEHIND_CLOUDFLARE` | off | Set to `1` when the server is behind Cloudflare |
| `SYNC_MAX_UPLOAD_MB` | `2048` | Largest file a person can upload |
| `SYNC_QUOTA_MB` | `20480` | Storage for each account. `0` means no limit |
| `SYNC_BACKUP_DIR` | `backups` in the data folder | Where nightly backups go |
| `SYNC_BACKUP_COPY_DIR` | none | Folder for the Second Copy, on another disk |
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
