# Security

This server stores accounts and church files. Report security problems privately, so they can be fixed before they're public.

## Report a problem

Open this repository's Security tab and choose **Report a vulnerability**. Only the maintainers can see the report.

Include:

- The version, from `https://<your address>/health`.
- What an attacker could do.
- Steps to reproduce it.

Test only on a server you run yourself. Don't include passwords or anyone's real data.

This is a small volunteer project, so a reply may take a few days. You'll be named in the release notes for the fix if you want to be.

## Who can read the files

Connections use HTTPS, but the server doesn't encrypt the files it stores. Whoever runs the server can read everyone's library, and so can anyone who gets a copy of its data folder or a backup. Account passwords are stored only as hashes. If you set up email, the mail server's password is stored as you typed it, in `mail-password.json` in the data folder. It isn't in backups. The same goes for a shared folder's password in `server.env`. Sign in only to a server run by someone you trust, and keep backups somewhere private. That includes a Second Copy on a USB drive: everyone who uses that computer can usually open it.

The server's own Safety Copies, made before an update, hold the same accounts and password hashes as a backup.

## Local Connections

Local Connections are off until you turn them on. They're encrypted with a key the server makes for itself. Church Show shows the Server Code, which is worked out from that key, and sends nothing until you say that the code matches. After that it accepts only that key.

The key is in `local-identity.pem` in the data folder. It isn't in backups or Safety Copies. Anyone who gets that file can pretend to be your server on your network. To replace it, turn Local Connections off, remove the file and turn them on again. Computers that signed in with the web address learn the new key by themselves. The others have to remove the server in Church Show and add it again with the new code.

Never run a copy of the whole data folder beside the original. It has the same key and accepts the same sign-ins, so computers can't tell the two apart, and people's work is split between them. For a trial copy, restore a backup into an empty data folder and leave Local Connections off there.

The server accepts these connections only from private network addresses. Don't forward port 47811 on your router, because Docker can hide where a visitor comes from.

Someone on your network can't use up the server's connections. The number of Local Connections is limited, new ones replace those that haven't signed in, and one account, or one address, can keep at most half of them. When you turn an account off or sign a computer out, its Local Connections end within a few seconds. A sign-in has to arrive within 10 seconds. Over the web address it has 30 seconds, and when too many connections are open, the server closes ones that aren't asking for anything.

Anyone can ask the server to prove that its saved Web Address is its own. It answers with its public key and a signature, and signs for no other address.

While it's announcing itself, the server sends its name, ID and port to everyone on its network every five seconds. You can turn that off.

## The first admin

Until the first account is made, anyone who can open the server's address can see that it has none. Making the first admin needs the Setup Code from the server's log, so only people who can read the log can do it. The code changes at each start and stops working once there's an account.

On Windows, an installed server keeps the code in a file in its data folder instead. Only the server and the computer's administrators can open it, and it's removed once there's an account. "Church Show Sync" in the Start menu asks for an administrator's permission, reads the code and opens the setup page with it. From then on, programs of the person who's signed in to Windows could read the code in the browser. So do the first setup in a Windows account you trust.

## What the server sends out

Once a day the server asks GitHub for the newest version of this project. It sends no version number, church name or ID. GitHub sees the server's internet address. An admin can turn this off under Settings, or set `SYNC_UPDATE_CHECK` to `0`. If you set up email, the server also connects to your mail server.

## Check where the image came from

GitHub builds the Docker image from this repository and signs a record of it. With the [GitHub CLI](https://cli.github.com/), sign in with `gh auth login` and check it like this:

```sh
gh attestation verify oci://ghcr.io/rfischer1984/church-show-sync:latest --repo rfischer1984/church-show-sync
```

## Versions

Only the newest version gets security fixes.
