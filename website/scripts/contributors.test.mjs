import assert from 'node:assert/strict';
import { test } from 'node:test';
import { buildContributorSnapshot, isBot, sortContributorActivity } from './contributors.mjs';

const pullRequest = (login, extra = {}) => ({
  login,
  avatarUrl: `https://avatars.githubusercontent.com/${login}`,
  profileUrl: `https://github.com/${login}`,
  createdAt: '2026-01-02T00:00:00Z',
  mergedAt: '2026-01-03T00:00:00Z',
  ...extra,
});

const commit = (login, contributions, extra = {}) => ({ login, contributions, type: 'User', ...extra });

function snapshot(mergedPullRequests = [], commitContributors = []) {
  return buildContributorSnapshot({
    repository: 't8y2/motty',
    stars: 1,
    generatedAt: '2026-01-01T00:00:00.000Z',
    mergedPullRequests,
    commitContributors,
  });
}

test('bots never reach the wall', () => {
  assert.equal(isBot('Copilot', 'Bot'), true);
  assert.equal(isBot('dependabot[bot]', 'User'), true);
  assert.equal(isBot('', 'User'), true);
  assert.equal(isBot('t8y2', 'User'), false);

  const data = snapshot([pullRequest('Copilot', { type: 'Bot' }), pullRequest('dependabot[bot]')], [commit('Copilot', 9, { type: 'Bot' })]);
  assert.deepEqual(data.contributors, []);
});

test('a merged pull request is enough to be listed', () => {
  const data = snapshot([pullRequest('zipg')], []);

  assert.equal(data.contributors.length, 1);
  assert.equal(data.contributors[0].login, 'zipg');
  assert.equal(data.contributors[0].mergedPullRequests, 1);
  assert.equal(data.contributors[0].commits, 0);
  assert.equal(data.contributors[0].firstContributionAt, '2026-01-02T00:00:00Z');
  assert.equal(data.contributors[0].latestContributionAt, '2026-01-03T00:00:00Z');
});

test('a landed commit is enough when the pull request never merged', () => {
  // An organization fork is landed as a commit authored by the contributor and
  // the pull request is closed, not merged; that person still built the product.
  const data = snapshot([], [commit('ethonchen', 1)]);

  assert.deepEqual(
    data.contributors.map((contributor) => [contributor.login, contributor.commits, contributor.mergedPullRequests]),
    [['ethonchen', 1, 0]],
  );
});

test('commits and merged pull requests for one login are merged, not duplicated', () => {
  const data = snapshot([pullRequest('t8y2'), pullRequest('t8y2')], [commit('T8Y2', 1460)]);

  assert.equal(data.contributors.length, 1);
  assert.equal(data.contributors[0].login, 'T8Y2');
  assert.equal(data.contributors[0].mergedPullRequests, 2);
  assert.equal(data.contributors[0].commits, 1460);
});

test('ranking is by commits, then merged pull requests, then login', () => {
  const ranked = sortContributorActivity([
    { login: 'zeta', commits: 2, mergedPullRequests: 0 },
    { login: 'Beta', commits: 0, mergedPullRequests: 4 },
    { login: 'alpha', commits: 2, mergedPullRequests: 1 },
    { login: 'alpha', commits: 2, mergedPullRequests: 0 },
  ]);

  assert.deepEqual(
    ranked.map((contributor) => `${contributor.login}:${contributor.commits}:${contributor.mergedPullRequests}`),
    ['alpha:2:1', 'alpha:2:0', 'zeta:2:0', 'Beta:0:4'],
  );
});

test('a contributor with neither a commit nor a merged pull request is dropped', () => {
  assert.deepEqual(snapshot([], [commit('ghost', 0)]).contributors, []);
});
