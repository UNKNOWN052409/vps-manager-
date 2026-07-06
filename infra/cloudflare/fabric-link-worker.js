// Fabric Link Relay Worker
// 9router-style stable URLs for rotating Cloudflare quick tunnels.
//
// Cloudflare setup:
// 1. Create a KV namespace, bind it as FABRIC_LINKS.
// 2. Optional: set secret env var RELAY_REGISTER_TOKEN.
// 3. Route both links.example.com/* and *.links.example.com/* to this Worker.
// 4. Run Fabric Core with:
//    ./omegavps.sh --serve --quick-tunnel --relay-url https://links.example.com
//
// Public URL format: https://r<shortId>.links.example.com
// The Core re-registers the latest trycloudflare backend on every start.

const ID_RE = /^r?([a-f0-9]{8}|[a-z0-9]{6,32})$/i;

function json(data, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "content-type": "application/json; charset=utf-8" },
  });
}

function normalizeShortId(value) {
  const raw = String(value || "").toLowerCase().trim();
  const match = raw.match(ID_RE);
  return match ? match[1] : "";
}

function isAllowedBackend(url) {
  try {
    const u = new URL(url);
    return u.protocol === "https:" && u.hostname.endsWith(".trycloudflare.com");
  } catch {
    return false;
  }
}

async function handleRegister(request, env) {
  if (request.method !== "POST") return json({ error: "method_not_allowed" }, 405);

  if (env.RELAY_REGISTER_TOKEN) {
    const expected = `Bearer ${env.RELAY_REGISTER_TOKEN}`;
    if (request.headers.get("authorization") !== expected) {
      return json({ error: "unauthorized" }, 401);
    }
  }

  const body = await request.json().catch(() => null);
  const shortId = normalizeShortId(body?.shortId);
  const tunnelUrl = String(body?.tunnelUrl || "").trim().replace(/\/+$/, "");

  if (!shortId) return json({ error: "invalid_short_id" }, 400);
  if (!isAllowedBackend(tunnelUrl)) return json({ error: "invalid_tunnel_url" }, 400);

  await env.FABRIC_LINKS.put(`link:${shortId}`, tunnelUrl, {
    metadata: { updatedAt: new Date().toISOString() },
  });

  return json({ ok: true, shortId, tunnelUrl });
}

async function handleProxy(request, env) {
  const incoming = new URL(request.url);
  const hostPart = incoming.hostname.split(".")[0] || "";
  const shortId = normalizeShortId(hostPart);
  if (!shortId) {
    return json({ ok: true, service: "Fabric Link Relay", usage: "https://r<shortId>.your-domain" });
  }

  const backend = await env.FABRIC_LINKS.get(`link:${shortId}`);
  if (!backend) return json({ error: "link_not_found", shortId }, 404);

  const target = new URL(backend);
  target.pathname = incoming.pathname;
  target.search = incoming.search;

  const headers = new Headers(request.headers);
  headers.set("x-fabric-link-id", shortId);
  headers.set("x-forwarded-host", incoming.host);

  const init = {
    method: request.method,
    headers,
    body: ["GET", "HEAD"].includes(request.method) ? undefined : request.body,
    redirect: "manual",
  };

  return fetch(target.toString(), init);
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    if (url.pathname === "/health") return json({ ok: true });
    if (url.pathname === "/api/tunnel/register") return handleRegister(request, env);
    return handleProxy(request, env);
  },
};
