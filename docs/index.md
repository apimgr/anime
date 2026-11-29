# Anime Quotes

Anime Quotes serves a curated, embedded collection through a server-rendered web interface, REST API, GraphQL, and companion CLI. The dataset is read-only and public.

## Quick Start

For a local deployment, start the production Compose stack from the repository root:

```sh
docker compose -f docker/docker-compose.yml up -d
```

The stack binds the service to `172.17.0.1:64580` on the Docker host. See the [installation guide](installation.md) for binary downloads, service installation, and platform-specific details. On a running installation, the API explorers are available at `/server/docs/swagger` and `/server/docs/graphql`.

## Features

- Public random, list, and filtered quote access through REST, GraphQL, and `anime-cli`, with CLI server-health checks
- Responsive, localized browser pages with consent controls, preferences, and an installable PWA
- Anonymous owner tokens for MCP access and token management; no human accounts or quote mutations
- Security and contact reporting with abuse controls, encrypted report storage, and optional OpenPGP support
- Public discovery through `robots.txt`, sitemaps, Atom/RSS feeds, `llms.txt`, and `security.txt`
- Operator-managed Tor and I2P overlays, scheduled maintenance, verified backups, notifications, and authenticated metrics

## Links

- [Repository](https://github.com/apimgr/anime)
- [ReadTheDocs documentation](https://apimgr-anime.readthedocs.io/)
- [License](https://github.com/apimgr/anime/blob/main/LICENSE.md)

On a running installation, the browser explorers are available at `/server/docs/swagger` and `/server/docs/graphql`.

The [configuration guide](configuration.md) documents scheduler tasks, metrics, GeoIP and security dataset updates, backup and restore, notification delivery, TLS renewal, log rotation, staged updates, and overlay settings. [Installation](installation.md) covers supported service managers and privilege setup.

Server-rendered pages are `/`, `/quotes`, `/server/about`, `/server/help`, `/server/help/mcp`, `/server/preferences`, `/server/preferences/tokens`, `/server/preferences/sync`, `/server/security`, `/server/security/policy`, `/server/security/thanks`, `/server/security/report/{tracking_id}`, `/server/contact`, `/server/privacy`, `/server/terms`, `/server/dpo`, `/server/docs/swagger`, and `/server/docs/graphql`. `/server/healthz` is the canonical health page; `/healthz` is an optional direct alias when `server.healthz.root.enabled` is true. `/server` redirects to `/server/about`. See [API reference](api.md) for machine routes and action endpoints.

## Documentation

- [Installation](installation.md)
- [Configuration](configuration.md)
- [API reference](api.md)
- [CLI reference](cli.md)
- [Security](security.md)
- [Integrations](integrations.md)
- [Development](development.md)
- [Translation guide](translating.md)

## License

MIT. See the [license file](https://github.com/apimgr/anime/blob/main/LICENSE.md).
