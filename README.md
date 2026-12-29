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
- Backs up its database and files every night, checks each backup, and can keep a Second Copy on another drive.
- Emails the admins if backups fail, when you set up a mail server.
- Tells admins when a newer version of the server is out.

## Set it up with Docker

You need:

- A computer that stays on, with [Docker](https://docs.docker.com/get-started/get-docker/) and Docker Compose.
- A web address, such as `sync.example.org`, that points to that computer.
- Ports 80 and 443 open from the internet to that computer.

The server runs on Intel, AMD and ARM computers, including a 64-bit Raspberry Pi.

Use a Linux computer if you can. On a Mac or Windows computer, Docker may show the server one address for every visitor. Then 50 wrong sign-ins from anyone can stop everyone from signing in for up to 15 minutes.

Church Show only connects over HTTPS. The setup includes [Caddy](https://caddyserver.com/), which gets and renews the certificate for you.

1. Make a folder named `church-show-sync` and open a terminal in it.

2. Download [compose.yaml](https://github.com/rfischer1984/church-show-sync/releases/latest/download/compose.yaml) into the folder:

   ```sh
   curl -fLO https://github.com/rfischer1984/church-show-sync/releases/latest/download/compose.yaml
   ```

3. Make a file named `.env` in the same folder with this line. Use your own address.

   ```sh
   SYNC_DOMAIN=sync.example.org
   ```

4. Start the server:

   ```sh
   docker compose up -d
   ```

5. Find the Setup Code in the server's log. It looks like `ACDE-FGHJ-KMNP`. If there's more than one, use the newest.

   ```sh
   docker compose logs sync
   ```

6. Open `https://<your address>/admin` and make your admin account with the code.

7. Add an account for each person under Users.

Keep the folder and its name. Docker names the server's data after the folder, so a folder with another name starts an empty server. If you see the setup page when you expected your church's data, don't make an account. Check the folder first.

You can also make the first admin with a command, which prints a password:

```sh
docker compose exec sync suite-sync user add pat@example.org "Pat Lee" --admin
```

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

The admin page says when a newer version of the server is out and links to what changed. The server never updates itself. Pick a weekday, and run these in the server's folder:

```sh
docker compose pull
docker compose up -d
```

If `.env` has a `SYNC_VERSION` line, remove it or change its number first.

Before a different version uses the database, the server makes a Safety Copy of it. If it can't, for example because the disk is full, it doesn't start and leaves the database as it was. `docker compose logs sync` says why. The server keeps the newest two Safety Copies in `safety-copies` in the data folder. They hold only the database, so they don't replace backups.

### Update from 0.24.0a or older

Those versions were built from this project's files. To change to the ready-made server and keep your data:

1. Make a backup.
2. Rename the old `compose.yaml` to `compose-old.yaml`, and keep the project's other files.
3. Download the new [compose.yaml](https://github.com/rfischer1984/church-show-sync/releases/latest/download/compose.yaml) into **the same folder**. If you changed the old file, make the same changes in the new one.
4. Run `docker compose pull`, and then `docker compose up -d`.

To go back, delete the new `compose.yaml`, rename `compose-old.yaml` to `compose.yaml`, and run `docker compose up -d --build`. Nothing you saved is lost.

### Stay on one version, or go back

If you're going back, first write down the newest file name under Safety Copies on the admin page's Settings. You need it if the older version can't use the data.

Add the version to `.env`, and run `docker compose up -d`:

```sh
SYNC_VERSION=0.25.0a
```

To follow the newest version again, remove the line and update as above.

You can go back one version unless the [changelog](CHANGELOG.md) says otherwise. Versions before 0.25.0a have no ready-made image.

If the older version can't use the data, restore the Safety Copy. Everything saved since the update is then lost from the server. With the older version in `.env`:

```sh
docker compose stop sync
docker compose run --rm sync restore /data/safety-copies/<file name>
docker compose up -d
```

Use the file name you wrote down. If you didn't, try to start the older version. If it can't use the data, its log lists the Safety Copies.

## Settings

Set these under `environment` in `compose.yaml`. An admin can also change the storage and backup limits, the Second Copy folder and the check for new server versions on the admin page, and a value saved there wins.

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
| `SYNC_UPDATE_CHECK` | on | Set to `0` so the server doesn't ask GitHub once a day whether a newer version is out |
| `SYNC_UPDATE_URL` | GitHub's address | Where to ask instead, for testing |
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
