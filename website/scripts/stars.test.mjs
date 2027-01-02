import assert from 'node:assert/strict';
import { test } from 'node:test';
import { onRequest } from '../functions/api/stars.ts';

function memoryCache() {
  const store = new Map();
  return {
    async match(request) {
      return store.get(request.url)?.clone();
    },
    async put(request, response) {
      store.set(request.url, response.clone());
    },
  };
}

function stubEdge(fetchImpl) {
  const originalCaches = globalThis.caches;
  const originalFetch = globalThis.fetch;
  globalThis.caches = { default: memoryCache() };
  globalThis.fetch = fetchImpl;
  return () => {
    globalThis.caches = originalCaches;
    globalThis.fetch = originalFetch;
  };
}

test('serves the live star count and caches it at the edge', async () => {
  let calls = 0;
  const restore = stubEdge(async () => {
    calls += 1;
    return Response.json({ stargazers_count: 7085 });
  });
  try {
    const request = new Request('https://motty.page/api/stars');
    const first = await onRequest({ request });
    assert.equal(first.status, 200);
    assert.deepEqual(await first.json(), { stars: 7085 });
    assert.match(first.headers.get('Cache-Control'), /s-maxage=3600/);

    const second = await onRequest({ request });
    assert.equal(second.status, 200);
    assert.deepEqual(await second.json(), { stars: 7085 });
    assert.equal(calls, 1);
  } finally {
    restore();
  }
});

test('an upstream failure is not cached so the snapshot can stay', async () => {
  let calls = 0;
  const restore = stubEdge(async () => {
    calls += 1;
    return new Response('rate limited', { status: 403 });
  });
  try {
    const request = new Request('https://motty.page/api/stars');
    const first = await onRequest({ request });
    assert.equal(first.status, 502);
    assert.equal(first.headers.get('Cache-Control'), 'no-store');
    assert.equal((await onRequest({ request })).status, 502);
    assert.equal(calls, 2);
  } finally {
    restore();
  }
});

test('a malformed upstream payload is rejected instead of rendered', async () => {
  const restore = stubEdge(async () => Response.json({ stargazers_count: '7085' }));
  try {
    const request = new Request('https://motty.page/api/stars');
    assert.equal((await onRequest({ request })).status, 502);
  } finally {
    restore();
  }
});

test('only GET is accepted', async () => {
  const response = await onRequest({ request: new Request('https://motty.page/api/stars', { method: 'POST' }) });
  assert.equal(response.status, 405);
  assert.equal(response.headers.get('Allow'), 'GET');
});
