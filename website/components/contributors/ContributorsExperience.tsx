'use client';

import { useEffect, useMemo, useRef, useState } from 'react';
import { Award, Download, LogOut, Search } from 'lucide-react';
import type { ContributorActivity, ContributorActivityData } from '@/lib/contributorActivity';
import { formatNumber, rankContributors } from '@/lib/contributors';
import type { Lang } from '@/lib/i18n';
import { ContributorCertificate, certificateDate, downloadContributorCertificate } from "./ContributorCertificate";
import { ContributorsGrid } from './ContributorsGrid';
import styles from './ContributorsExperience.module.css';

type AuthUser = { login: string; avatarUrl: string; profileUrl: string };
type AuthState =
  | { status: 'loading' }
  | { status: 'signed-out' }
  | { status: 'unconfigured' }
  | { status: 'signed-in'; user: AuthUser };

const copy = {
  en: {
    title: 'Thanks for building Motty',
    intro:
      "Verify your GitHub identity to receive your open-source contributor certificate.",
    signIn: 'Verify with GitHub',
    contributors: 'contributors',
    merged: 'merged pull requests',
    commits: 'repository commits',
    stars: 'GitHub stars',
    directory: 'Contributor directory',
    search: 'Search GitHub login',
    loadMore: 'Load more',
    noResults: 'No matching contributor.',
    signedInAs: 'Verified as',
    claim: 'Open my certificate',
    notEligible: 'This GitHub account does not have a contribution accepted into Motty yet.',
    actions: 'Get involved',
    reportIssue: 'Report an issue',
    viewGuide: 'Development guide',
    signOut: 'Sign out',
    sampleTitle: "Certificate sample",
    sampleCertificate: "View sample certificate",
    certificate: "Open-source contributor certificate",
    download: 'Download certificate',
    close: 'Close',
  },
  zh: {
    title: '感谢你参与 Motty',
    intro: "用 GitHub 验证身份，领取你的开源贡献者证书。",
    signIn: '使用 GitHub 验证身份',
    contributors: '位贡献者',
    merged: '个已合并 PR',
    commits: '次仓库提交',
    stars: '个 GitHub Star',
    directory: '完整贡献者名单',
    search: '搜索 GitHub 用户名',
    loadMore: '加载更多',
    noResults: '没有匹配的贡献者。',
    signedInAs: '已验证身份',
    claim: '打开我的证书',
    notEligible: '这个 GitHub 账号暂时还没有被 Motty 接受的贡献。',
    actions: '参与贡献',
    reportIssue: '报告问题',
    viewGuide: '参与开发',
    signOut: '退出验证',
    sampleTitle: "证书样张",
    sampleCertificate: "查看证书样张",
    certificate: "开源贡献者证书",
    download: '下载贡献者证书',
    close: '关闭',
  },
} as const;

const DIRECTORY_PAGE_SIZE = 24;

function GithubMark() {
  return (
    <svg viewBox="0 0 24 24" width={19} height={19} fill="currentColor" aria-hidden="true">
      <path d="M12 .5C5.73.5.5 5.73.5 12c0 5.08 3.29 9.39 7.86 10.91.58.11.79-.25.79-.56v-2.2c-3.2.7-3.87-1.36-3.87-1.36-.52-1.33-1.28-1.68-1.28-1.68-1.05-.72.08-.71.08-.71 1.16.08 1.77 1.19 1.77 1.19 1.03 1.77 2.7 1.26 3.36.96.1-.75.4-1.26.73-1.55-2.55-.29-5.24-1.28-5.24-5.69 0-1.26.45-2.29 1.19-3.1-.12-.29-.52-1.46.11-3.05 0 0 .97-.31 3.18 1.18a11.1 11.1 0 0 1 5.8 0c2.2-1.49 3.17-1.18 3.17-1.18.63 1.59.23 2.76.11 3.05.74.81 1.19 1.84 1.19 3.1 0 4.42-2.7 5.39-5.26 5.68.41.36.78 1.06.78 2.14v3.17c0 .31.21.68.8.56A11.51 11.51 0 0 0 23.5 12C23.5 5.73 18.27.5 12 .5z" />
    </svg>
  );
}

export function ContributorsExperience({ data, lang }: { data: ContributorActivityData; lang: Lang }) {
  const text = copy[lang];
  const [auth, setAuth] = useState<AuthState>({ status: 'loading' });
  const [query, setQuery] = useState('');
  const [certificateMode, setCertificateMode] = useState<"personal" | "sample" | null>(null);
  const certificateDialog = useRef<HTMLDialogElement>(null);
  const [directoryLimit, setDirectoryLimit] = useState(DIRECTORY_PAGE_SIZE);
  const directoryList = useRef<HTMLOListElement>(null);
  const nextContributor = useRef<number | null>(null);

  const mergedPullRequests = useMemo(
    () => data.contributors.reduce((total, contributor) => total + contributor.mergedPullRequests, 0),
    [data.contributors],
  );
  const commits = useMemo(
    () => data.contributors.reduce((total, contributor) => total + contributor.commits, 0),
    [data.contributors],
  );
  const verifiedContributor = useMemo(() => {
    if (auth.status !== 'signed-in') return null;
    return (
      data.contributors.find(
        (contributor) => contributor.login.toLowerCase() === auth.user.login.toLowerCase(),
      ) ?? null
    );
  }, [auth, data.contributors]);
  const sampleContributor = data.contributors[0];
  const previewContributor = verifiedContributor ?? sampleContributor;
  const selectedContributor = certificateMode === "personal" ? verifiedContributor : certificateMode === "sample" ? sampleContributor : null;
  const issuedOn = certificateMode === "personal" ? certificateDate() : undefined;

  useEffect(() => {
    const dialog = certificateDialog.current;
    if (!dialog) return;
    if (selectedContributor && !dialog.open) dialog.showModal();
    if (!selectedContributor && dialog.open) dialog.close();
  }, [selectedContributor]);

  const ranked = useMemo(() => rankContributors(data.contributors), [data.contributors]);
  const normalizedQuery = query.trim().toLowerCase();
  const visible = normalizedQuery
    ? ranked.filter(({ contributor }) => contributor.login.toLowerCase().includes(normalizedQuery))
    : ranked.slice(0, directoryLimit);

  useEffect(() => {
    if (nextContributor.current === null) return;
    directoryList.current?.children[nextContributor.current]?.querySelector('a')?.focus();
    nextContributor.current = null;
  }, [directoryLimit]);

  useEffect(() => {
    fetch('/api/auth/me', { credentials: 'include' })
      .then(async (response) => (response.ok ? response.json() : null))
      .then((result: { authenticated?: boolean; configured?: boolean; user?: AuthUser } | null) => {
        if (result?.authenticated && result.user) setAuth({ status: 'signed-in', user: result.user });
        else if (result && result.configured === false) setAuth({ status: 'unconfigured' });
        else setAuth({ status: 'signed-out' });
      })
      .catch(() => setAuth({ status: 'signed-out' }));
  }, []);

  function signIn() {
    const returnTo = `${window.location.pathname}${window.location.search}`;
    window.location.assign(`/api/auth/github/start?returnTo=${encodeURIComponent(returnTo)}`);
  }

  async function signOut() {
    await fetch('/api/auth/logout', { method: 'POST', credentials: 'include' }).catch(() => undefined);
    setAuth({ status: 'signed-out' });
    setCertificateMode(null);
  }

  return (
    <div className={styles.experience}>
      <section className={styles.hero}>
        <div className={styles.heroCopy}>
          <div className={styles.heroBrand}><img src="/icon-512.png" alt="" width={30} height={30} />Motty</div>
          <h1>{text.title}</h1>
          <p>{text.intro}</p>

          {auth.status === "signed-in" ? (
            <div className={styles.verifiedPanel}>
              <img src={auth.user.avatarUrl} alt="" width={34} height={34} />
              <div><small>{text.signedInAs}</small><strong>@{auth.user.login}</strong></div>
              <button type="button" className={styles.logoutButton} onClick={signOut} aria-label={text.signOut}>
                <LogOut size={16} aria-hidden />
              </button>
            </div>
          ) : null}

          <div className={styles.heroActions}>
            {verifiedContributor ? (
              <button type="button" className={styles.primaryButton} onClick={() => setCertificateMode("personal")}>
                <Award size={17} aria-hidden /> {text.claim}
              </button>
            ) : sampleContributor ? (
              <button type="button" className={styles.primaryButton} onClick={() => setCertificateMode("sample")}>
                {text.sampleCertificate}
              </button>
            ) : null}
            {auth.status === "signed-out" ? (
              <button type="button" className={styles.githubButton} onClick={signIn}><GithubMark /> {text.signIn}</button>
            ) : null}
          </div>

          {auth.status === "signed-in" && !verifiedContributor ? (
            <p className={styles.notEligible}>{text.notEligible}</p>
          ) : null}

          <dl className={styles.heroMetrics}>
            <div><dt>{text.contributors}</dt><dd>{formatNumber(data.contributors.length, lang)}</dd></div>
            <div><dt>{text.merged}</dt><dd>{formatNumber(mergedPullRequests, lang)}</dd></div>
            <div><dt>{text.commits}</dt><dd>{formatNumber(commits, lang)}</dd></div>
            <div><dt>{text.stars}</dt><dd>{formatNumber(data.stars, lang)}</dd></div>
          </dl>
        </div>

        {previewContributor ? (
          <ContributorCertificate contributor={previewContributor} lang={lang} sample={!verifiedContributor} compact />
        ) : null}
      </section>

      <section id="contributor-directory" className={styles.directorySection}>
        <div className={styles.directoryHeader}>
          <h2>{text.directory}</h2>
          <label>
            <Search size={17} aria-hidden />
            <input
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              placeholder={text.search}
              aria-label={text.search}
            />
          </label>
        </div>
        {visible.length > 0 ? (
          <ContributorsGrid id="contributor-results" listRef={directoryList} contributors={visible} lang={lang} />
        ) : (
          <p className={styles.empty} role="status">{text.noResults}</p>
        )}
        {!normalizedQuery && directoryLimit < ranked.length ? (
          <button
            type="button"
            className={styles.directoryToggle}
            aria-controls="contributor-results"
            onClick={() => {
              nextContributor.current = directoryLimit;
              setDirectoryLimit(directoryLimit + DIRECTORY_PAGE_SIZE);
            }}
          >
            {text.loadMore}
          </button>
        ) : null}

        <nav id="contributor-actions" className={styles.contributorActions} aria-label={text.actions}>
          <a href="https://github.com/t8y2/motty/issues/new">{text.reportIssue}</a>
          <a href="https://github.com/t8y2/motty/issues/11">{text.viewGuide}</a>
        </nav>
      </section>

      <dialog
        ref={certificateDialog}
        className={styles.modal}
        aria-label={certificateMode === "sample" ? text.sampleTitle : text.certificate}
        onClose={() => setCertificateMode(null)}
        onClick={(event) => {
          if (event.target === event.currentTarget) event.currentTarget.close();
        }}
      >
        {selectedContributor ? (
          <div>
            <ContributorCertificate
              contributor={selectedContributor}
              lang={lang}
              sample={certificateMode === "sample"}
              date={issuedOn}
            />
            <div className={styles.modalActions}>
              {certificateMode === "personal" && issuedOn ? (
                <button type="button" className={styles.primaryButton} onClick={() => downloadContributorCertificate(selectedContributor, lang, issuedOn)}>
                  <Download size={17} aria-hidden /> {text.download}
                </button>
              ) : null}
              <button type="button" className={styles.githubButton} onClick={() => certificateDialog.current?.close()}>
                {text.close}
              </button>
            </div>
          </div>
        ) : null}
      </dialog>
    </div>
  );
}
