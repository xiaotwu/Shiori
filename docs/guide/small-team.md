# Small Team Install

This setup runs Shiori on one machine for a team of a few people up to a few dozen. It has two containers: Shiori and PostgreSQL. Shiori runs the web app, the real-time server and the background jobs in one process and keeps uploaded files on disk. You don't need Redis, an object server or any passwords.

Use the [full Docker stack](./docker.md) when you need several API replicas, S3 storage or the optional AI service.

## Start Shiori

You need Docker with the Compose plugin (Docker Desktop on Mac and Windows).

**From a release.** Releases after v1.0.0 include `shiori-<version>-small-team.zip`. Download it from the [releases page](https://github.com/xiaotwu/Shiori/releases), unzip it, and in that folder run:

```bash
docker compose up -d --wait
```

The bundle's `compose.yaml` is this setup pinned to the published image, so nothing is built on your machine. In the commands on this page, leave out `-f docker-compose.small.yml`.

**From source.** From a [Shiori source checkout](https://github.com/xiaotwu/Shiori), run:

```bash
docker compose -f docker-compose.small.yml up -d --build --wait
```

Open [localhost:8080](http://localhost:8080). Shiori asks you to set up the first account, which becomes the **administrator**. The first start also generates a database password and a key for file download links. Both stay in Docker volumes; you never need to see them.

## Administration

Administrators find **Administration** in the account menu. The page shows:

- **Health**: the database, file storage, connection security and backups, each marked OK, needs attention or problem.
- **Who can create an account**: anyone who can reach Shiori, or only people with an invitation. With invitations only, invite people from a team or a file; the invitation link lets them create an account with the email it was sent to.
- **Backups**: the schedule, recent backups, **Back up now** and a download for each finished backup.
- **People**: every account, and who is an administrator. Shiori always keeps at least one.

An instance that existed before administrators were added has none. Make an account an administrator from the host:

```bash
docker compose -f docker-compose.small.yml exec shiori shiori admin grant you@example.com
```

## Let your team in

Teammates need an address they can open, given in `SHIORI_PUBLIC_URL`. Put settings in a `.env` file next to `docker-compose.small.yml` and run the `up` command again.

**Same office or home network.** Use the machine's LAN address:

```bash
SHIORI_PUBLIC_URL=http://192.168.1.20:8080
```

Traffic on a plain `http://` address is not encrypted. Use it only on a network you trust. Shiori logs a warning at startup.

**Over the internet.** Put Shiori behind HTTPS and set the HTTPS address:

```bash
SHIORI_PUBLIC_URL=https://shiori.example.com
SHIORI_PUBLISH_HOST=127.0.0.1
SHIORI_TRUSTED_PROXIES=172.16.0.0/12
```

Any of these works without opening ports on your router:

- **Tailscale.** Install it on the host and on each teammate's device, then run `tailscale serve --bg 8080` on the host. Use the `https://<host>.<tailnet>.ts.net` address it prints. Only people in your tailnet can reach Shiori.
- **Cloudflare Tunnel.** Point a tunnel at `http://localhost:8080` and use the hostname you assign it.
- **Your own reverse proxy.** With a domain and an open port 443, Caddy gets a certificate on its own: `reverse_proxy localhost:8080`.

`SHIORI_PUBLISH_HOST=127.0.0.1` keeps port 8080 private to the host, so the only way in is through HTTPS. `SHIORI_TRUSTED_PROXIES` lets Shiori see each person's address behind the proxy, so one busy user can't use up everyone's rate limit. The `172.16.0.0/12` value covers Docker's default networks. If Shiori logs a different proxy address, use that one.

| Setting | Default | Purpose |
|---------|---------|---------|
| `SHIORI_PUBLIC_URL` | `http://localhost:8080` | Address people open |
| `SHIORI_PORT` | `8080` | Port on the host |
| `SHIORI_PUBLISH_HOST` | `0.0.0.0` | Host interface to listen on |
| `SHIORI_TRUSTED_PROXIES` | _(empty)_ | Your HTTPS proxy's address |
| `SHIORI_IMAGE` | `shiori-server:local` | Run a published image instead of building |

## Back up

Shiori backs itself up every 24 hours and keeps the newest 7 backups. Each backup is one `.tar.gz` file with the database and every uploaded file, written to `/data/backups` in the `shiori_data` volume. Administrators can also start one with **Back up now** and download any finished backup from the Administration page.

The backups live on the same disk as Shiori. Download one regularly and keep it somewhere else; a backup on the same disk doesn't help when that disk fails. To copy all of them to the host instead:

```bash
docker compose -f docker-compose.small.yml cp shiori:/data/backups ./shiori-backups
```

| Setting | Default | Purpose |
|---------|---------|---------|
| `SHIORI_BACKUP_INTERVAL` | `24h` | Time between scheduled backups, at least `1h`. `0` backs up only on request |
| `SHIORI_BACKUP_KEEP` | `7` | Number of finished backups to keep |

## Restore

Restoring replaces everything in this Shiori with the backup. Stop Shiori, restore, then start it again:

```bash
docker compose -f docker-compose.small.yml stop shiori
docker compose -f docker-compose.small.yml run --rm --no-deps shiori restore --replace /data/backups/shiori-20261203T092210Z-71a12d81.tar.gz
docker compose -f docker-compose.small.yml start shiori
```

Use the name of the backup you want; **Administration** lists them. To restore a backup you downloaded, first copy it in with `docker compose -f docker-compose.small.yml cp <file> shiori:/data/backups/`. The files that were in place before the restore are kept in `/data/files.before-restore-<time>`; delete that folder once Shiori looks right. A newer Shiori can restore an older backup; an older Shiori refuses a newer one.

## Give teammates the app

Teammates open `SHIORI_PUBLIC_URL` in a browser, install it from the browser as an app, or use the desktop app. See [Apps for your team](./apps.md).

## Upgrade

Pull the new source (or set a new `SHIORI_IMAGE`), choose **Back up now**, then run the `up` command again. Shiori applies database migrations when it starts. To go back to an older version afterwards, restore the backup you took with that older version.

## Check the install

```bash
docker compose -f docker-compose.small.yml exec shiori shiori doctor
```

Every line should say PASS or SKIP.
