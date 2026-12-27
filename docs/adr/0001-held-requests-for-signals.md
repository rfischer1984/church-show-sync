# Send signals with held requests, not a live connection

A computer asks the server whether anything is new, and the server holds that request open for up to 50 seconds until there is a signal to send. We chose this over WebSockets or server-sent events because it uses the HTTP code both sides already have, needs no new dependency, and passes through Caddy and Cloudflare like any other request. The cost is one new request per computer about every 50 seconds. Installed copies of Church Show will rely on this route, so it can't be removed later.

A signal says only which kind of thing may be new. The computer then fetches it with the ordinary requests, so permission checks stay in one place and a lost signal does no harm.
