/**
 * Live GitHub star count for the landing nav pill, served as a Cloudflare Pages
 * Function (`functions/api/stars`).
 *
 * The build-time snapshot in website/data/stars.json is the first paint; this
 * endpoint keeps the pill current between the weekly contributor syncs without
 * rebuilding the site. GitHub's unauthenticated API allows 60 requests per hour
 * per IP, so a successful answer is cached at the edge for an hour. Failures
 * are not cached: the function answers 502 and the pill keeps the snapshot.
 */

const REPOSITORY = 't8y2/motty';
const EDGE_TTL_SECONDS = 60 * 60;
const BROWSER_TTL_SECONDS = 5 * 60;

type Context = { request: Request };

function jsonResponse(body: unknown, init: ResponseInit): Response {
  return new Response(JSON.stringify(body), {
    ...init,
    headers: { 'Content-Type': 'application/json; charset=utf-8', ...init.headers },
  });
}

async function fetchStarCount(): Promise<number | null> {
  try {
    const response = await fetch(`https://api.github.com/repos/${REPOSITORY}`, {
      headers: {
        Accept: 'application/vnd.github+json',
        'X-GitHub-Api-Version': '2022-11-28',
        'User-Agent': 'motty-website',
      },
    });
    if (!response.ok) return null;
    const body = (await response.json()) as { stargazers_count?: unknown };
    const stars = body.stargazers_count;
    if (typeof stars !== 'number' || !Number.isInteger(stars) || stars <= 0) return null;
    return stars;
  } catch {
    return null;
  }
}

export async function onRequest({ request }: Context): Promise<Response> {
  if (request.method !== 'GET') {
    return new Response('Method Not Allowed', { status: 405, headers: { Allow: 'GET' } });
  }

  // `default` is Cloudflare's per-zone cache; TypeScript's DOM lib only knows
  // the browser CacheStorage surface.
  const cache = (caches as CacheStorage & { default: Cache }).default;
  const cacheKey = new Request(new URL('/api/stars', request.url).toString(), { method: 'GET' });

  const cached = await cache.match(cacheKey);
  if (cached) return cached;

  const stars = await fetchStarCount();
  if (stars === null) {
    return jsonResponse({ error: 'star count unavailable' }, { status: 502, headers: { 'Cache-Control': 'no-store' } });
  }

  const response = jsonResponse(
    { stars },
    {
      status: 200,
      headers: {
        'Cache-Control': `public, max-age=${BROWSER_TTL_SECONDS}, s-maxage=${EDGE_TTL_SECONDS}`,
      },
    },
  );
  await cache.put(cacheKey, response.clone());
  return response;
}
