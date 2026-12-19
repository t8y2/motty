import type { ContributorActivity } from '@/lib/contributorActivity';

export type Contributor = {
  login: string;
  avatar_url: string;
  html_url: string;
  contributions: number;
};

/**
 * GitHub serves avatars from `avatars.githubusercontent.com` and honours the
 * `s` size parameter; asking for 64px instead of the default 460px keeps the
 * landing page's wall of avatars small.
 */
export function contributorAvatarUrl(avatarUrl: string, size = 64): string {
  try {
    const url = new URL(avatarUrl);
    if (url.hostname !== 'avatars.githubusercontent.com') return avatarUrl;
    url.searchParams.set('s', String(size));
    return url.toString();
  } catch {
    return avatarUrl;
  }
}

export function contributorsFromActivity(contributors: readonly ContributorActivity[]): Contributor[] {
  return contributors.map((contributor) => ({
    login: contributor.login,
    avatar_url: contributor.avatarUrl,
    html_url: contributor.profileUrl,
    contributions: contributor.commits,
  }));
}
