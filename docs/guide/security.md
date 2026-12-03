# Authentication & Security

Shiori implements session-based authentication with several security measures.

## Authentication Flow

1. User registers with email, password, and display name
2. Password is hashed with **bcrypt** (default cost)
3. A 32-byte cryptographically random session token is generated
4. Token is stored in PostgreSQL with an expiration (7 days)
5. The server sets the `wb_session` cookie with `HttpOnly` and `SameSite=Lax`. HTTPS production deployments also set `Secure`.
6. The web client also receives a token for authenticated API requests and stores it in localStorage.

## Session Management

- Sessions are stored in PostgreSQL with automatic expiration
- Redis caching (when available) reduces database lookups
- Session cache TTL: 15 minutes (refreshed on access)
- Expired sessions are cleaned up hourly by a background routine
- Logout invalidates the session immediately

## WebSocket Authentication

WebSocket connections require a valid session before upgrade. Browsers send the HttpOnly session cookie. The document endpoint at `/ws/v2` also accepts bearer credentials from non-browser clients and validates each session against PostgreSQL.

The document endpoint limits rejected handshakes by client IP and limits authenticated handshakes by account. Session lookups allow a burst of 64 per IP for shared gateways, with a sustained rate of two lookups per second per IP and a cap of 64 concurrent checks per API replica. The legacy `/ws` endpoint has its own per-IP rate limit. Configure [trusted proxies](../reference/configuration.md) for the specific reverse proxies that forward client addresses.

Private image requests and document sync each have a separate budget of 30 requests per second with a burst of 60 per authenticated account on each API replica. Image reads still check the current board access and association before serving the file. The editor shares image downloads within the open board session and releases their object URLs when that session closes or loses access.

## Room Access Control

- Rooms are owned by the user who created them
- Workshop lists files the current account can access through personal ownership, a Team Project role, or a direct file grant
- Owners can invite registered Shiori users by email with `view`, `comment`, or `edit` permission
- Owners can configure board-link permissions: `restricted`, `anyone-view`, `anyone-comment`, or `anyone-edit`
- Public link permissions apply to authenticated users who have the board URL; unauthenticated viewers still need to sign in first
- Document reads, exports, and collaboration subscriptions check current access
- Document commands require owner or edit permission
- Room rename through the room API and deletion remain owner-only

## Security Headers

- CORS is configured per environment (restrict `CORS_ORIGINS` in production)
- Credentials are included in CORS configuration
- Session cookies are set with `HttpOnly` flag

## Best Practices for Production

1. **Use HTTPS** with a reverse proxy and set `ENVIRONMENT=production` for secure session cookies.
2. **Restrict CORS origins** by setting `CORS_ORIGINS` to the deployment's HTTPS origin.
3. **Set unique credentials** for PostgreSQL and object storage.
4. **Use Redis** for session caching and multi-server collaboration.
5. **Protect instance backups** because they contain account data and active sessions. Follow the [operations guide](./operations.md).
6. **Run `shiori doctor`** after each change. In production it fails the `security` check while PostgreSQL or object storage still use the sample credentials (`postgres`, `minioadmin`) or `CORS_ORIGINS` contains `*`, and the API logs the same warnings at startup.

WebSockets accept only same-host pages and the exact `CORS_ORIGINS` entries; a `*` entry is ignored for them. In production the legacy board socket reads the session from the cookie or an `Authorization` header, never from a `token` query parameter.
