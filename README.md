# Church Show Sync

Church Show Sync is the server that connects your church's [Church Show](https://github.com/rfischer1984/church-show) computers. It syncs libraries, services and media between them, so a service you build on a laptop at home is on the tech booth computer when you get to church.

It's one Go program with a SQLite database, and you host it yourself. Church Show works on a single computer without it.

The server is in alpha. Keep backups, and install updates on a weekday so you have time to go back.

## What it does

- Syncs each person's library to every computer they sign in to.
- Hosts Team Libraries, where several people work on the same services, with version history, comments and permissions.
- Shares media folders between accounts.
- Creates each week's service from a team template.
- Has an admin page at `/admin` for users, teams, computers, shows, backups and storage limits.
- Backs up the database and uploaded files every night and checks each backup. It can keep a Second Copy on another drive.
- Emails the admins when backups fail, if you set up a mail server.
- Tells admins when a newer server version is out.
- Accepts Local Connections: encrypted connections on your own network, without a web address.

## Install it on Windows

Use this if you don't know Docker. You need a computer with 64-bit Windows 10 or 11, or Windows Server 2019 or newer, that stays on. The other computers need Church Show 0.91.0 or newer.

1. On the [releases page](https://github.com/rfischer1984/church-show-sync/releases), open the newest version and download the file that ends in `-windows.msi`.
2. Open it and choose **Install**. Windows asks for an administrator. The installer isn't signed yet, so Windows may first say that it protected your PC. If you downloaded it from the page above, choose **More info**, then **Run anyway**. A computer with Smart App Control turned on doesn't offer that and can't install it.
3. Choose **Finish**. Windows asks for an administrator once more, because only an administrator may see the Setup Code. Your browser then opens the setup page with the code filled in. Give the server your church's name and make your admin account.
4. On another computer on the same network, open Settings in Church Show, choose **Account**, then **Add Server…**, and pick your server. If Church Show is signed in to another server, sign out there first. Compare the Server Code with the one on the admin page, choose **The Codes Match**, and sign in.
5. Add an account for each person under Users.

The server runs in the background and starts with the computer, before anyone signs in. **Church Show Sync** in the Start menu opens the admin page, which opens only on that computer.

Other things to know:

- **Sleep:** nobody can sync while the computer sleeps. In Windows's settings, search for "sleep" and set it to **Never** while plugged in.
- **Network:** Windows must treat your network as private. On a public one, the firewall keeps other computers out. The admin page tells you when that's so.
- **Your data** is in `C:\ProgramData\Church Show Sync`. Only the server and the computer's administrators can open it.
- **When it doesn't start,** choose Church Show Sync in the Start menu, and then **Start it**. If that doesn't help, it says why. The log is in `logs` in the data folder.
- **Update:** run the newer installer. To go back, run the older one. Accounts, files and backups stay.
- **Uninstall:** in Windows's settings, under Apps. Your data stays in the folder above, and a new installation finds it again. Delete the folder yourself if you don't want it anymore.

### Keep a Second Copy on Windows

Make a folder on a USB drive, such as `E:\Church Show Sync`. On the admin page, open Settings, type the folder under Second Copy and choose **Use This Folder**.

Everyone who uses the computer can usually open a USB drive, and so can whoever finds it. The copy holds everyone's libraries and password hashes. If others use the computer without being administrators, use a folder on a NAS instead.

For a folder on another computer or a NAS, type its full path, such as `\\nas\backups\church-show`. The server can't see drive letters that a person set up for a network folder. If the folder needs a name and password:

1. Make an account on the NAS that can open only that folder.
2. Open Notepad with **Run as administrator** and type these lines, with your own account:

   ```sh
   SYNC_BACKUP_COPY_DIR=\\nas\backups\church-show
   SYNC_BACKUP_COPY_USER=nas\churchbackup
   SYNC_BACKUP_COPY_PASSWORD=its password
   ```

3. Choose **Save as**. Set the file type to **All files**, or Notepad adds `.txt` to the name and the server doesn't find it. Type this as the file name:

   ```
   C:\ProgramData\Church Show Sync\server.env
   ```

4. Restart the computer. The Second Copy then uses that folder, unless you chose another on the admin page. In that case, choose this one there.

The password is stored as you typed it. Only the server and administrators can open the file.

### Use commands and settings on Windows

Open a terminal with **Run as administrator** for the [commands](#commands), such as `suite-sync backup`. The [settings](#settings) go in `server.env` in the data folder, one on each line. [Keep a Second Copy on Windows](#keep-a-second-copy-on-windows) says how to make that file. Restart the server after you change them:

```sh
net stop ChurchShowSync
net start ChurchShowSync
```

### Restore a backup, or move from Docker, on Windows

1. On the old server, make a backup and copy the whole backup folder to the Windows computer, for example on a USB drive. Then stop the old server for good.
2. Install the server on Windows. You don't need to make an account.
3. In a terminal opened with **Run as administrator**, restore the newest backup and restart the server:

   ```sh
   suite-sync restore "E:\backups\sync-1797860000.sqlite"
   net stop ChurchShowSync
   net start ChurchShowSync
   ```

4. Open **Church Show Sync** in the Start menu and sign in. Under Settings, choose the Second Copy folder again, because the old path isn't on this computer, and type the mail password again if you use email.

5. Connect the computers:
   - **With a web address:** make it lead to the new server, as under [Add a web address on Windows](#add-a-web-address-on-windows). Computers that signed in with it then carry on by themselves. Until then they can't sync.
   - **Without one:** the new server has another key, so each computer has to be connected again. In Church Show, open Settings and **Account**. Choose **Sign Out**, then **Remove**, then **Add Server…**, and compare the new Server Code. The computer downloads everything again.

### Add a web address on Windows

The installed server doesn't get a certificate by itself. Use a reverse proxy or tunnel on the same computer, and send it to `http://127.0.0.1:8099`. Set `SYNC_TRUSTED_PROXIES=127.0.0.1` in `server.env`, and also `SYNC_BEHIND_CLOUDFLARE=1` for a Cloudflare tunnel, and restart the server. Then type the address on the admin page, under Local Connections in Settings. Computers learn it the next time they connect on your network.

## Set it up with Docker

You need:

- A computer that stays on, running [Docker](https://docs.docker.com/get-started/get-docker/) and Docker Compose.
- A web address, such as `sync.example.org`, that points to that computer.
- Ports 80 and 443 open from the internet to that computer.

If every computer is on one network, you can do without the web address and the ports. See [Use it on your own network only](#use-it-on-your-own-network-only).

The server runs on Intel, AMD and ARM computers, including a 64-bit Raspberry Pi.

Use Linux if you can. Docker on a Mac or Windows computer may give the server the same IP address for every visitor. The sign-in limit counts by address, so 50 wrong sign-ins from anyone can lock everyone out for up to 15 minutes.

Over the internet, Church Show only connects over HTTPS. `compose.yaml` includes [Caddy](https://caddyserver.com/), which gets and renews the certificate.

1. Make a folder named `church-show-sync` and open a terminal in it.

2. Download [compose.yaml](https://raw.githubusercontent.com/rfischer1984/church-show-sync/main/compose.yaml) into the folder. If your browser shows it as text, save the page as `compose.yaml`.

   ```sh
   curl -fLO https://raw.githubusercontent.com/rfischer1984/church-show-sync/main/compose.yaml
   ```

3. Make a file named `.env` in the same folder with this line. Use your own address.

   ```sh
   SYNC_DOMAIN=sync.example.org
   ```

4. Start the server:

   ```sh
   docker compose up -d
   ```

5. Find the Setup Code in the server's log. It looks like `ACDE-FGHJ-KMNP` and comes after the words "Setup Code". If there's more than one, use the newest.

   ```sh
   docker compose logs sync
   ```

6. Open `https://<your address>/admin` and make your admin account with the code.

7. Add an account for each person under Users.

Don't rename the folder. Docker Compose names the data volume after it, so a folder with another name starts an empty server. If you see the setup page when you expected your church's data, check the folder name before you make an account.

You can also make the first admin from the command line. This prints a password:

```sh
docker compose exec sync suite-sync user add pat@example.org "Pat Lee" --admin
```

If you already run a reverse proxy, remove the `caddy` service from `compose.yaml` and send your proxy to port 8099. Set `SYNC_TRUSTED_PROXIES` to your proxy's address.

If the server is behind Cloudflare, set `SYNC_BEHIND_CLOUDFLARE` to `1`. Cloudflare's free plan refuses single uploads over 100 MB.

## Connect Church Show

1. In Church Show, open Settings and choose Account.
2. Type your address in Server address, starting with `https://`.
3. Type your email and password, then sign in.

Repeat this on each computer.

## Local Connections

With Local Connections on, computers on the server's own network connect straight to it. Large media stays on your network, and Cloudflare's upload limit doesn't apply. This needs Church Show 0.91.0 or newer. Older versions keep using the web address.

A computer that's already signed in learns the local address by itself. It uses that address when the server is in reach, and the web address everywhere else.

### Turn it on with Docker

1. Find the local IP address of the computer that runs the server, such as `192.168.1.20`. Set your router to keep it the same.

2. In `compose.yaml`, add the marked lines to `sync`, with your own address. The rest of `sync` stays as it is:

   ```yaml
     sync:
       image: ghcr.io/rfischer1984/church-show-sync:${SYNC_VERSION:-latest}
       restart: unless-stopped
       environment:
         SYNC_TRUSTED_PROXIES: 172.29.83.0/24,fd5c:7a1e:83::/64
         SYNC_LOCAL_ADDRESS: 192.168.1.20   # add this line
       ports:                               # add this line and the next
         - "47811:47811"
       volumes:
         - sync_data:/data
       networks: [web]
   ```

3. Update to 0.26.0a or newer and start it. An older server ignores the new setting.

   ```sh
   docker compose pull
   docker compose up -d
   ```

4. On the admin page, open Settings. Local Connections shows the Server Code and the address. Give the server a name, check that the Web Address is right and choose **Save**. It must be the same address that people type in Church Show. Without it, computers that sign in over the internet can't find the local one.

Don't forward port 47811 on your router. The server turns away visitors from outside your network, but Docker can hide where a visitor comes from.

### Connect a computer that isn't signed in yet

If your server has a web address, type that in Church Show, as under [Connect Church Show](#connect-church-show). The computer finds the local address by itself, and people can sign in from anywhere.

If it has none:

1. In Church Show, open Settings and choose Account.
2. Pick the server from the list. If it isn't there, type its local address. A server in Docker isn't listed, because its announcement doesn't leave the container.
3. Compare the Server Code with the one on the admin page, or in the server's log. Only continue if they match.
4. Type your email and password, then sign in.

Church Show asks for the code once on each computer. If it later says that the server has another key, it doesn't connect. When you've rebuilt the server from a backup, that's expected: remove the server in Church Show and add it again with the new code. The computer then downloads everything again. When you haven't, find out why before you sign in.

### Use it on your own network only

A server without a web address needs no Caddy and no open ports to the internet. Laptops then sync only while they're on the same network.

1. Follow steps 1 and 2 under [Set it up with Docker](#set-it-up-with-docker).

2. In `compose.yaml`, remove the whole `caddy` service. Turn on Local Connections as in the steps above, and add one more line under `ports`, for the admin page:

   ```yaml
       ports:
         - "47811:47811"
         - "127.0.0.1:8099:8099"
   ```

3. Run `docker compose up -d`.

4. In a browser on that computer, open `http://localhost:8099/admin` and make your admin account with the Setup Code from the log.

The admin page then opens only on that computer. If it has no screen, make the first admin with the command under [Set it up with Docker](#set-it-up-with-docker), and find the Server Code in the log. An admin can add accounts and reset passwords in Church Show on any computer.

### Add a web address later

1. In `compose.yaml`, put the `caddy` service back, or download the file again and add your Local Connections lines to it.
2. Add `SYNC_DOMAIN` to `.env`, point the address to the server and open ports 80 and 443, as under [Set it up with Docker](#set-it-up-with-docker). Then run `docker compose up -d`.
3. On the admin page, open Settings, type the address under Local Connections and choose **Save**.

Each computer learns the address the next time it connects on your own network. Until then it works only there. Signing in and changing a password still need your own network on those computers.

## Back up and restore

The server makes a backup every night and keeps the newest seven. When there are several from one day, it removes the extras first. A backup is listed only after the database and every uploaded file have been copied and checked. If one fails, the server retries every hour and the admin page shows the reason. Once a week the server rereads every backed-up file to find damage.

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

The server puts a small marker file in the folder. When the drive isn't connected, the server doesn't find the marker, so it writes nothing and shows a warning. After you connect the drive again, run `docker compose restart sync`.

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

The key for Local Connections isn't in backups either. On a new server they're off after a restore, unless the setup file turns them on. If the new server replaces the old one, turn them on under Settings. Once the web address leads to the new server, computers that signed in with it carry on by themselves. On a computer that signed in on your network, remove the server in Church Show and add it again with the new Server Code.

### Try things out on a copy

Restore a backup into an empty data folder on another computer, and leave Local Connections off there. Don't let computers that people use sign in to it.

Never run a copy of the whole data folder beside the original. The copy has the same key and accepts the same sign-ins, so computers can't tell the two apart. Some work would go to one server and some to the other, and nothing brings it together again. To move the server to another computer, stop the old one for good before you start the new one.

## Update

The admin page says when a newer version of the server is out and links to what changed. The server never updates itself. Pick a weekday, and run these in the server's folder:

```sh
docker compose pull
docker compose up -d
```

If `.env` has a `SYNC_VERSION` line, remove it or change its number first.

Before a different version uses the database, the server makes a Safety Copy of it. If it can't, for example because the disk is full, it doesn't start and leaves the database as it was. `docker compose logs sync` says why. The server keeps the newest two Safety Copies in `safety-copies` in the data folder. They hold only the database, so they don't replace backups.

### Update from 0.24.0a or older

Those versions were built from source. To switch to the published image and keep your data:

1. Make a backup.
2. Rename the old `compose.yaml` to `compose-old.yaml`, and keep the project's other files.
3. Download the new [compose.yaml](https://raw.githubusercontent.com/rfischer1984/church-show-sync/main/compose.yaml) into **the same folder**. If you changed the old file, make the same changes in the new one.
4. Run `docker compose pull`, and then `docker compose up -d`.

To go back, delete the new `compose.yaml`, rename `compose-old.yaml` to `compose.yaml`, and run `docker compose up -d --build`. Your data stays in place.

### Stay on one version, or go back

If you're going back, first write down the newest file name under Safety Copies on the admin page's Settings. You need it if the older version can't use the data.

Add the version to `.env`, and run `docker compose up -d`:

```sh
SYNC_VERSION=0.25.0a
```

To follow the newest version again, remove the line and update as above.

You can go back one version unless the [changelog](CHANGELOG.md) says otherwise. Versions before 0.25.0a have no published image.

If the older version can't use the data, restore the Safety Copy. Everything saved since the update is then lost from the server. With the older version in `.env`:

```sh
docker compose stop sync
docker compose run --rm sync restore /data/safety-copies/<file name>
docker compose up -d
```

Use the file name you wrote down. If you didn't, try to start the older version. If it can't use the data, its log lists the Safety Copies.

## Settings

Set these under `environment` in `compose.yaml`, or in `server.env` on Windows. An admin can also change the storage and backup limits, the Second Copy folder, Local Connections and the check for new server versions on the admin page, and a value saved there wins.

| Setting | Default | What it does |
| --- | --- | --- |
| `SYNC_DATA` | `data` (`/data` in Docker, `C:\ProgramData\Church Show Sync` when installed on Windows) | Folder for the database and files. Don't change it on a server that was installed on Windows |
| `SYNC_ADDR` | `0.0.0.0:8099` (`127.0.0.1:8099` when installed on Windows) | Address and port the server listens on |
| `SYNC_TRUSTED_PROXIES` | none | Addresses or ranges of your reverse proxies, separated by commas |
| `SYNC_BEHIND_CLOUDFLARE` | off | Set to `1` when the server is behind Cloudflare |
| `SYNC_LOCAL` | off (on when installed on Windows) | Set to `1` to accept Local Connections, on a server outside Docker |
| `SYNC_LOCAL_ADDRESS` | none | The server's local IP address, for Docker. Also turns Local Connections on |
| `SYNC_LOCAL_LISTEN` | `:47811` | Address and port for Local Connections |
| `SYNC_MAX_UPLOAD_MB` | `2048` | Largest file a person can upload |
| `SYNC_QUOTA_MB` | `20480` | Storage for each account. `0` means no limit |
| `SYNC_BACKUP_DIR` | `backups` in the data folder | Where nightly backups go |
| `SYNC_BACKUP_COPY_DIR` | none | Folder for the Second Copy, on another disk |
| `SYNC_BACKUP_COPY_USER`, `SYNC_BACKUP_COPY_PASSWORD` | none | On Windows, the sign-in for a Second Copy folder on another computer |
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

## Help and contributing

- [Open an issue](../../issues) to report a bug or suggest a change.
- Read [CONTRIBUTING.md](CONTRIBUTING.md) before you open a pull request.
- Report security problems privately, as [SECURITY.md](SECURITY.md) explains.
- Follow the [code of conduct](CODE_OF_CONDUCT.md).

## License

Church Show Sync uses the [GNU Affero General Public License v3.0](LICENSE). You can use, change and share it. If you run a changed version for other people over a network, you must offer them your source code.
