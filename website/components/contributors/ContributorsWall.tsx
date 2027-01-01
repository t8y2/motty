import Link from 'next/link';
import { ContributorsGrid } from './ContributorsGrid';
import { formatNumber, rankContributors } from '@/lib/contributors';
import type { ContributorActivity } from '@/lib/contributorActivity';
import type { Lang } from '@/lib/i18n';
import styles from './ContributorsWall.module.css';

const LANDING_LIMIT = 12;

const WALL_TEXT: Record<Lang, { explore: (count: string) => string; certificate: string }> = {
  en: {
    explore: (count) => 'View all ' + count + ' contributors',
    certificate: 'Download contributor certificate',
  },
  zh: {
    explore: (count) => '查看全部 ' + count + ' 位贡献者',
    certificate: '下载贡献者证书',
  },
};

export function ContributorsWall({
  contributors,
  title,
  desc,
  lang,
}: {
  contributors: readonly ContributorActivity[];
  title: string;
  desc: string;
  lang: Lang;
}) {
  if (contributors.length === 0) return null;

  const visible = rankContributors(contributors.slice(0, LANDING_LIMIT));
  const contributorsHref = '/' + lang + '/contributors';
  const text = WALL_TEXT[lang];

  return (
    <>
      <div className={styles.head}>
        <div>
          <h2>{title}</h2>
          <p>{desc}</p>
        </div>
        <Link href={contributorsHref} prefetch={false} className={styles.link}>
          {text.certificate}
        </Link>
      </div>
      <ContributorsGrid contributors={visible} lang={lang} />
      <div className={styles.footer}>
        <Link href={contributorsHref + '#contributor-directory'} prefetch={false} className={styles.more}>
          {text.explore(formatNumber(contributors.length, lang))}
        </Link>
      </div>
    </>
  );
}
