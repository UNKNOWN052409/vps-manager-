# Fabric Link Relay

This is the same pattern 9router uses for stable URLs over rotating quick tunnels.

## How it works

1. Core starts a Cloudflare quick tunnel and receives a random backend URL:
   `https://random.trycloudflare.com`
2. Fabric keeps a local short ID in `~/.omegavps/tunnel.env`.
3. Core registers the latest backend with this Worker:
   `POST /api/tunnel/register { shortId, tunnelUrl }`
4. Users connect to the stable wildcard URL:
   `https://r<shortId>.links.example.com`
5. Worker looks up `shortId -> latest backend` in KV and proxies the request.

The public URL stays stable; only the backend mapping changes.

## Deploy

Create a Cloudflare Worker with:

- KV binding: `FABRIC_LINKS`
- Optional Worker secret: `RELAY_REGISTER_TOKEN`
- Routes:
  - `links.example.com/*`
  - `*.links.example.com/*`

Worker source: `fabric-link-worker.js`

Then run:

```bash
./omegavps.sh --serve --quick-tunnel \
  --relay-url https://links.example.com \
  --relay-secret "$RELAY_REGISTER_TOKEN"
```

Fabric will print a stable URL like:

```text
https://r3fa12c9d.links.example.com
```
