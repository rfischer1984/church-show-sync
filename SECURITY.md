# Security

This server holds accounts and church files. Please report security problems privately so there's time to fix them before others learn about them.

## Report a problem

Open this repository's Security tab and choose **Report a vulnerability**. Only the maintainers can see the report.

Include:

- The version, from `https://<your address>/health`.
- What someone could do with the problem.
- The steps to make it happen.

Test only on a server you run yourself. Don't include passwords or anyone's real data.

This is a small volunteer project, so a reply may take a few days. You'll be named in the release notes for the fix if you want to be.

## Who can read the files

Connections use HTTPS, but the server doesn't encrypt the files it stores. Whoever runs the server can read everyone's library, and so can anyone who gets a copy of its data folder or a backup. Account passwords are stored only as hashes. If you set up email, the mail server's password is stored as you typed it, in `mail-password.json` in the data folder. It isn't in backups. Sign in only to a server run by someone you trust, and keep backups somewhere private.

The server's own Safety Copies, made before an update, hold the same accounts and password hashes as a backup.

## The first admin

Until the first account is made, anyone who can open the server's address can see that it has none. Making the first admin needs the Setup Code from the server's log, so only people who can read the log can do it. The code changes at each start and stops working once there's an account.

## What the server sends out

Once a day the server asks GitHub for the newest version of this project. It sends no version number, church name or ID. GitHub sees the server's internet address. An admin can turn this off under Settings, or set `SYNC_UPDATE_CHECK` to `0`. If you set up email, the server also connects to your mail server.

## Check where the image came from

GitHub builds the Docker image from this repository and signs a record of it. With the [GitHub CLI](https://cli.github.com/), sign in with `gh auth login` and check it like this:

```sh
gh attestation verify oci://ghcr.io/rfischer1984/church-show-sync:latest --repo rfischer1984/church-show-sync
```

## Versions

Only the newest version gets security fixes.
