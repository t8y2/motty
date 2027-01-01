import type { ContributorActivity } from '@/lib/contributorActivity';

import type { Lang } from '@/lib/i18n';

export type RankedContributor = { contributor: ContributorActivity; position: number };

const numberFormat: Record<Lang, Intl.NumberFormat> = {
  en: new Intl.NumberFormat('en-US'),
  zh: new Intl.NumberFormat('zh-CN'),
};

export function formatNumber(value: number, lang: Lang) {
  return numberFormat[lang].format(value);
}

/**
 * Request smaller avatars from GitHub for the contributor grid.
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

export function rankContributors(contributors: readonly ContributorActivity[]): RankedContributor[] {
  return contributors.map((contributor, index) => ({ contributor, position: index + 1 }));
}
