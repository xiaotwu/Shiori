# Small Team Install

This setup runs Shiori on one machine for a team of a few people up to a few dozen. It has two containers: Shiori and PostgreSQL. Shiori runs the web app, the real-time server and the background jobs in one process and keeps uploaded files on disk. You don't need Redis, an object server or any passwords.

Use the [full Docker stack](./docker.md) when you need several API replicas, S3 storage or the optional AI service.

## Start Shiori

You need Docker with the Compose plugin and a [Shiori source checkout](https://github.com/xiaotwu/Shiori). From the checkout, run:

```bash
docker compose -f docker-compose.small.yml up -d --build --wait
```

Open [localhost:8080](http://localhost:8080) and create the first account. The first start generates a database password and a key for file download links. Both stay in Docker volumes; you never need to see them.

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

All your data is in two volumes: the database and the uploaded files. Run these commands from the checkout to write a dated backup to `backups/`:

```bash
mkdir -p backups
docker compose -f docker-compose.small.yml exec -T postgres pg_dump -U shiori -d shiori -Fc > "backups/shiori-$(date +%F).dump"
docker compose -f docker-compose.small.yml run --rm --no-deps -v "$PWD/backups:/backup" --entrypoint tar shiori -czf "/backup/files-$(date +%F).tgz" -C /data files
```

Copy the `backups` folder off the machine. A backup that only lives on the same disk doesn't protect you when that disk fails.

To restore on a fresh install, start Shiori once so the volumes exist, then:

```bash
docker compose -f docker-compose.small.yml stop shiori
docker compose -f docker-compose.small.yml exec -T postgres pg_restore -U shiori -d shiori --clean --if-exists < backups/shiori-2026-12-03.dump
docker compose -f docker-compose.small.yml run --rm --no-deps -v "$PWD/backups:/backup" --entrypoint tar shiori -xzf /backup/files-2026-12-03.tgz -C /data
docker compose -f docker-compose.small.yml start shiori
```

## Upgrade

Pull the new source (or set a new `SHIORI_IMAGE`), take a backup, then run the `up` command again. Shiori applies database migrations when it starts.

## Check the install

```bash
docker compose -f docker-compose.small.yml exec shiori shiori doctor
```

Every line should say PASS or SKIP.
