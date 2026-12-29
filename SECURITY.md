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

## Versions

Only the newest version gets security fixes.
