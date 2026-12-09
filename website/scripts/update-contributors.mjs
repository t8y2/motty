import { resolve } from 'node:path';
import { buildContributorSnapshot } from './contributors.mjs';
import { writeContributorSnapshot, writeStarsSnapshot } from './contributor-snapshot.mjs';

// Run from the repository's root or from website/: the snapshot always lands in
// website/data/contributors.json, which the static build imports.
const repository = process.env.MOTTY_GITHUB_REPOSITORY || 't8y2/motty';
const token = process.env.GITHUB_TOKEN;
const outputPath = resolve(import.meta.dirname, '../data/contributors.json');
// The nav star pill only needs the number, so keep it in a tiny snapshot
// instead of bundling the full contributors list into the client.
const starsOutputPath = resolve(import.meta.dirname, '../data/stars.json');

const headers = {
  Accept: 'application/vnd.github+json',
  'X-GitHub-Api-Version': '2022-11-28',
  'User-Agent': 'motty-contributor-sync',
  ...(token ? { Authorization: `Bearer ${token}` } : {}),
};

function nextLink(linkHeader) {
  if (!linkHeader) return null;
  for (const part of linkHeader.split(',')) {
    const [url, rel] = part.split(';').map((value) => value.trim());
    if (rel === 'rel="next"') return url.slice(1, -1);
  }
  return null;
}

async function request(url, init) {
  const response = await fetch(url, { ...init, headers: { ...headers, ...init?.headers } });
  if (!response.ok) {
    const body = await response.text();
    throw new Error(`GitHub API ${response.status} for ${url}: ${body.slice(0, 240)}`);
  }
  return response;
}

async function fetchAll(path) {
  const records = [];
  let url = `https://api.github.com${path}${path.includes('?') ? '&' : '?'}per_page=100`;

  while (url) {
    const response = await request(url);
    const page = await response.json();
    if (!Array.isArray(page)) throw new Error(`Expected an array from ${url}`);
    records.push(...page);
    url = nextLink(response.headers.get('Link'));
  }

  return records;
}

/**
 * Every merged pull request with its author, over GraphQL: one page is 100
 * records and the fields are chosen, where the REST list would send whole pull
 * request bodies and take minutes on a repository this size.
 */
async function fetchMergedPullRequests() {
  const nodes = [];
  let cursor = null;

  for (;;) {
    const response = await request('https://api.github.com/graphql', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        query: `query($owner: String!, $name: String!, $cursor: String) {
          repository(owner: $owner, name: $name) {
            pullRequests(states: MERGED, first: 100, after: $cursor, orderBy: {field: CREATED_AT, direction: DESC}) {
              pageInfo { hasNextPage endCursor }
              nodes {
                createdAt
                mergedAt
                author { __typename login avatarUrl url }
              }
            }
          }
        }`,
        variables: { cursor, owner: repository.split('/')[0], name: repository.split('/')[1] },
      }),
    });

    const body = await response.json();
    if (body.errors) throw new Error(`GitHub GraphQL: ${JSON.stringify(body.errors).slice(0, 400)}`);
    const page = body.data.repository.pullRequests;
    nodes.push(...page.nodes);
    if (!page.pageInfo.hasNextPage) return nodes;
    cursor = page.pageInfo.endCursor;
  }
}

const [repositoryInfo, commitContributors, pullRequests] = await Promise.all([
  request(`https://api.github.com/repos/${repository}`).then((response) => response.json()),
  fetchAll(`/repos/${repository}/contributors?anon=0`),
  fetchMergedPullRequests(),
]);

const snapshot = buildContributorSnapshot({
  repository,
  stars: repositoryInfo.stargazers_count || 0,
  generatedAt: new Date().toISOString(),
  mergedPullRequests: pullRequests
    .filter((pullRequest) => pullRequest.mergedAt)
    .map((pullRequest) => ({
      login: pullRequest.author?.login,
      avatarUrl: pullRequest.author?.avatarUrl,
      profileUrl: pullRequest.author?.url,
      type: pullRequest.author?.__typename === 'Bot' ? 'Bot' : undefined,
      createdAt: pullRequest.createdAt,
      mergedAt: pullRequest.mergedAt,
    })),
  commitContributors,
});

if (await writeContributorSnapshot(outputPath, snapshot)) {
  console.log(`Wrote ${snapshot.contributors.length} contributors to ${outputPath}`);
} else {
  console.log('Contributor activity is unchanged');
}

if (await writeStarsSnapshot(starsOutputPath, snapshot.stars)) {
  console.log(`Wrote ${snapshot.stars} stars to ${starsOutputPath}`);
} else {
  console.log('Star count is unchanged');
}
