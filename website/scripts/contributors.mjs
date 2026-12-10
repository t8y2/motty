/**
 * The contributor wall's data rules, kept apart from the fetching so they can
 * be tested without a GitHub token.
 *
 * Eligibility is "your work is in the repository": a merged pull request, or a
 * commit credited to your account in the default branch. The second path is not
 * a loophole: an organization fork cannot be edited by a maintainer, so such a
 * pull request is landed as a commit authored by the contributor and closed
 * (see the repository's cross-repository rules). Counting only merged pull
 * requests would drop those people off their own wall.
 */

export function isBot(login, type) {
  if (!login) return true;
  if (type === 'Bot') return true;
  return login.endsWith('[bot]');
}

function later(left, right) {
  if (!left) return right;
  if (!right) return left;
  return right > left ? right : left;
}

function earlier(left, right) {
  if (!left) return right;
  if (!right) return left;
  return right < left ? right : left;
}

function contributorFor(contributors, user) {
  const key = user.login.toLowerCase();
  let contributor = contributors.get(key);
  if (!contributor) {
    contributor = {
      login: user.login,
      avatarUrl: user.avatarUrl,
      profileUrl: user.profileUrl,
      commits: 0,
      mergedPullRequests: 0,
      firstContributionAt: null,
      latestContributionAt: null,
    };
    contributors.set(key, contributor);
  } else {
    // A login can arrive first through a commit and later through a pull
    // request (or the other way round); the newest spellings win.
    contributor.login = user.login || contributor.login;
    contributor.avatarUrl = user.avatarUrl || contributor.avatarUrl;
    contributor.profileUrl = user.profileUrl || contributor.profileUrl;
  }
  return contributor;
}

/**
 * @param {{ repository: string; stars: number; generatedAt: string;
 *   mergedPullRequests: { login: string; avatarUrl?: string; profileUrl?: string; createdAt?: string | null; mergedAt?: string | null; type?: string }[];
 *   commitContributors: { login: string; avatar_url?: string; html_url?: string; contributions?: number; type?: string }[];
 * }} input
 */
export function buildContributorSnapshot({ repository, stars, generatedAt, mergedPullRequests, commitContributors }) {
  const contributors = new Map();

  for (const pullRequest of mergedPullRequests) {
    if (isBot(pullRequest.login, pullRequest.type)) continue;
    const contributor = contributorFor(contributors, {
      login: pullRequest.login,
      avatarUrl: pullRequest.avatarUrl || `https://github.com/${pullRequest.login}.png`,
      profileUrl: pullRequest.profileUrl || `https://github.com/${pullRequest.login}`,
    });
    contributor.mergedPullRequests += 1;
    contributor.firstContributionAt = earlier(contributor.firstContributionAt, pullRequest.createdAt);
    contributor.latestContributionAt = later(contributor.latestContributionAt, pullRequest.mergedAt);
  }

  for (const entry of commitContributors) {
    if (isBot(entry.login, entry.type)) continue;
    const contributor = contributorFor(contributors, {
      login: entry.login,
      avatarUrl: entry.avatar_url || `https://github.com/${entry.login}.png`,
      profileUrl: entry.html_url || `https://github.com/${entry.login}`,
    });
    contributor.commits = entry.contributions || 0;
  }

  return {
    repository,
    generatedAt,
    stars,
    contributors: sortContributorActivity(
      [...contributors.values()].filter(
        (contributor) => contributor.mergedPullRequests > 0 || contributor.commits > 0,
      ),
    ),
  };
}

/** Most commits first; ties by merged pull requests, then by login. */
export function sortContributorActivity(contributors) {
  return [...contributors].sort((left, right) => {
    const commitDifference = right.commits - left.commits;
    if (commitDifference !== 0) return commitDifference;

    const pullRequestDifference = right.mergedPullRequests - left.mergedPullRequests;
    if (pullRequestDifference !== 0) return pullRequestDifference;

    return left.login.localeCompare(right.login, 'en', { sensitivity: 'base' });
  });
}
