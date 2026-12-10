/**
 * The snapshot the contributor page renders, produced by
 * `scripts/update-contributors.mjs` and committed at `data/contributors.json`.
 * The page never queries GitHub at request time: a static export must render
 * the same wall from the same bytes everywhere.
 */
export type ContributorActivity = {
  login: string;
  avatarUrl: string;
  profileUrl: string;
  commits: number;
  mergedPullRequests: number;
  firstContributionAt: string | null;
  latestContributionAt: string | null;
};

export type ContributorActivityData = {
  repository: string;
  generatedAt: string;
  stars: number;
  contributors: ContributorActivity[];
};
