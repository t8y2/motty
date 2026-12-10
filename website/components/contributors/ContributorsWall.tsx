import Link from 'next/link';
import { contributorAvatarUrl, type Contributor } from '@/lib/contributors';
import type { Lang } from '@/lib/i18n';
import styles from './ContributorsWall.module.css';

const LANDING_LIMIT = 72;
const ROW_SIZES = [12, 16, 16, 16, 12] as const;

const WALL_TEXT: Record<Lang, { explore: (count: number) => string; certificate: string }> = {
  en: {
    explore: (count) => `Explore ${count}+ contributors`,
    certificate: 'Download contributor certificate',
  },
  zh: {
    explore: (count) => `查看 ${count}+ 位贡献者`,
    certificate: '下载贡献者证书',
  },
};

function ContributorAvatar({ contributor }: { contributor: Contributor }) {
  return (
    <a
      href={contributor.html_url}
      target="_blank"
      rel="noopener noreferrer"
      className={styles.avatar}
    >
      {/* eslint-disable-next-line @next/next/no-img-element */}
      <img
        src={contributorAvatarUrl(contributor.avatar_url)}
        alt={contributor.login}
        width={64}
        height={64}
        loading="lazy"
        decoding="async"
      />
      <span className={styles.tooltip}>
        <span className={styles.tooltipName}>{contributor.login}</span>
        <span className={styles.tooltipCount}>{contributor.contributions} commits</span>
      </span>
    </a>
  );
}

export function ContributorsWall({
  contributors,
  title,
  desc,
  lang,
}: {
  contributors: Contributor[];
  title: string;
  desc: string;
  lang: Lang;
}) {
  if (contributors.length === 0) return null;

  const visible = contributors.slice(0, LANDING_LIMIT);
  let offset = 0;
  const rows = ROW_SIZES.map((size) => {
    const row = visible.slice(offset, offset + size);
    offset += size;
    return row;
  });

  return (
    <>
      <div className={styles.head}>
        <h2>{title}</h2>
        <p>
          {desc}{' '}
          <Link href={`/${lang}/contributors`} prefetch={false} className={styles.link}>
            {WALL_TEXT[lang].explore(contributors.length)}
          </Link>
          <span className={styles.separator} aria-hidden="true">
            ·
          </span>
          <Link href={`/${lang}/contributors`} prefetch={false} className={styles.link}>
            {WALL_TEXT[lang].certificate}
          </Link>
        </p>
      </div>
      <div className={styles.wall}>
        {rows.map((row, rowIndex) => (
          <div className={styles.row} key={rowIndex}>
            {row.map((contributor) => (
              <ContributorAvatar key={contributor.login.toLowerCase()} contributor={contributor} />
            ))}
          </div>
        ))}
      </div>
    </>
  );
}
