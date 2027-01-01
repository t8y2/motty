import type { Ref } from 'react';
import { contributorAvatarUrl, formatNumber, type RankedContributor } from '@/lib/contributors';
import type { Lang } from '@/lib/i18n';
import styles from './ContributorsGrid.module.css';

export function ContributorsGrid({
  contributors,
  lang,
  id,
  listRef,
}: {
  contributors: readonly RankedContributor[];
  lang: Lang;
  id?: string;
  listRef?: Ref<HTMLOListElement>;
}) {
  return (
    <ol id={id} ref={listRef} className={styles.grid} role="list">
      {contributors.map(({ contributor, position }) => {
        const { login, avatarUrl, profileUrl, commits, mergedPullRequests } = contributor;
        const merged = formatNumber(mergedPullRequests, lang);
        return (
          <li key={login} value={position}>
            <a href={profileUrl} target="_blank" rel="noopener noreferrer" className={styles.entry}>
              <span aria-hidden="true" className={styles.position}>
                {String(position).padStart(2, '0')}
              </span>
              {/* eslint-disable-next-line @next/next/no-img-element */}
              <img src={contributorAvatarUrl(avatarUrl, 96)} alt="" width={40} height={40} loading="lazy" decoding="async" />
              <span className={styles.identity}>
                <strong>{login}</strong>
                <small>
                  {lang === 'zh' ? '合并 ' + merged + ' 个 PR' : merged + (mergedPullRequests === 1 ? ' merged PR' : ' merged PRs')}
                </small>
              </span>
              <span className={styles.commits}>
                <strong>{formatNumber(commits, lang)}</strong>
                <small>{lang === 'zh' ? '次提交' : commits === 1 ? 'commit' : 'commits'}</small>
              </span>
            </a>
          </li>
        );
      })}
    </ol>
  );
}
