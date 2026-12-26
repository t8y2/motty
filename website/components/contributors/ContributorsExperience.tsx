'use client';

import { useEffect, useMemo, useRef, useState } from 'react';
import { Award, Download, ExternalLink, LogOut, Search, ShieldCheck } from 'lucide-react';
import type { ContributorActivity, ContributorActivityData } from '@/lib/contributorActivity';
import type { Lang } from '@/lib/i18n';
import styles from './ContributorsExperience.module.css';

type AuthUser = { login: string; avatarUrl: string; profileUrl: string };
type AuthState =
  | { status: 'loading' }
  | { status: 'signed-out' }
  | { status: 'unconfigured' }
  | { status: 'signed-in'; user: AuthUser };

const copy = {
  en: {
    title: 'Your work is part of Motty.',
    intro:
      'Sign in with GitHub to verify your identity and collect a shareable certificate for the pull requests and commits accepted into Motty.',
    signIn: 'Verify with GitHub',
    contributors: 'contributors',
    merged: 'merged pull requests',
    commits: 'repository commits',
    stars: 'GitHub stars',
    directory: 'Contributor directory',
    search: 'Search GitHub login',
    showAll: 'Show all contributors',
    showLess: 'Show fewer contributors',
    noResults: 'No matching contributor.',
    signedInAs: 'Verified as',
    claim: 'Open my certificate',
    notEligible: 'This GitHub account does not have a contribution accepted into Motty yet.',
    contributionCallout: 'Land a focused pull request and join the wall.',
    viewGuide: 'How to contribute',
    signOut: 'Sign out',
    certificate: 'Open-source contributor',
    awardedTo: 'Presented to',
    certificateBody:
      'For work accepted and merged into Motty, helping make a faster native SSH workspace for everyone.',
    download: 'Download certificate',
    close: 'Close',
    mergedLabel: 'MERGED PULL REQUESTS',
    verified: 'GITHUB IDENTITY VERIFIED',
  },
  zh: {
    title: '你的代码，已经成为 Motty 的一部分。',
    intro: '使用 GitHub 验证身份，领取一张属于你的贡献者证书，记录被 Motty 接受的 Pull Request 和提交。',
    signIn: '使用 GitHub 验证身份',
    contributors: '位贡献者',
    merged: '个已合并 PR',
    commits: '次仓库提交',
    stars: '个 GitHub Star',
    directory: '完整贡献者名单',
    search: '搜索 GitHub 用户名',
    showAll: '展开全部贡献者',
    showLess: '收起贡献者名单',
    noResults: '没有匹配的贡献者。',
    signedInAs: '已验证身份',
    claim: '打开我的证书',
    notEligible: '这个 GitHub 账号暂时还没有被 Motty 接受的贡献。',
    contributionCallout: '提交一个专注、可合并的 Pull Request，加入这面贡献者墙。',
    viewGuide: '如何参与贡献',
    signOut: '退出验证',
    certificate: '开源项目贡献者',
    awardedTo: '授予',
    certificateBody: '感谢你的代码被 Motty 接受并合并，让每个人都能用上更快的原生 SSH 工作台。',
    download: '下载贡献者证书',
    close: '关闭',
    mergedLabel: '已合并 PULL REQUEST',
    verified: 'GITHUB 身份已验证',
  },
} as const;

const NUMBER_LOCALE: Record<Lang, string> = { en: 'en-US', zh: 'zh-CN' };

function formatNumber(value: number, lang: Lang) {
  return new Intl.NumberFormat(NUMBER_LOCALE[lang]).format(value);
}

function initials(login: string) {
  return login.slice(0, 2).toUpperCase();
}

function loadImage(source: string): Promise<HTMLImageElement | null> {
  return new Promise((resolve) => {
    const image = new Image();
    // GitHub avatars are served with `access-control-allow-origin: *`; asking
    // for CORS keeps the canvas exportable instead of tainted.
    image.crossOrigin = 'anonymous';
    image.onload = () => resolve(image);
    image.onerror = () => resolve(null);
    image.src = source;
  });
}

/** Wraps at word boundaries so the English body never runs past the border. */
function wrapCanvasText(context: CanvasRenderingContext2D, text: string, maxWidth: number): string[] {
  const words = text.split(' ');
  const lines: string[] = [];
  let line = '';
  for (const word of words) {
    const candidate = line ? `${line} ${word}` : word;
    if (line && context.measureText(candidate).width > maxWidth) {
      lines.push(line);
      line = word;
    } else {
      line = candidate;
    }
  }
  if (line) lines.push(line);
  return lines;
}

function paintCertificate(
  context: CanvasRenderingContext2D,
  contributor: ContributorActivity,
  lang: Lang,
  logo: HTMLImageElement | null,
  avatar: HTMLImageElement | null,
) {
  const text = copy[lang];

  context.fillStyle = '#fffdf8';
  context.fillRect(0, 0, 1800, 1120);

  context.beginPath();
  context.roundRect(92, 82, 1616, 956, 38);
  context.fill();
  context.strokeStyle = '#c9a227';
  context.lineWidth = 4;
  context.strokeRect(126, 116, 1548, 888);
  context.strokeStyle = 'rgba(201, 162, 39, 0.38)';
  context.lineWidth = 1;
  context.strokeRect(144, 134, 1512, 852);

  if (logo) context.drawImage(logo, 196, 174, 58, 58);
  context.fillStyle = '#0a8f6b';
  context.font = '800 32px ui-monospace, monospace';
  context.fillText('MOTTY', 276, 216);
  context.font = '600 24px ui-monospace, monospace';
  context.fillText('NATIVE SSH WORKSPACE', 396, 216);
  context.fillStyle = '#8a6d18';
  context.font = '700 22px ui-monospace, monospace';
  context.fillText(text.verified, 196, 260);

  context.fillStyle = '#1b2a24';
  context.font = '800 70px sans-serif';
  context.fillText(text.certificate, 196, 410);
  context.fillStyle = '#74787a';
  context.font = '500 28px sans-serif';
  context.fillText(text.awardedTo, 196, 474);
  context.fillStyle = '#0a8f6b';
  context.font = '800 104px sans-serif';
  context.fillText(`@${contributor.login}`, 196, 596);

  context.fillStyle = '#5c6662';
  context.font = '400 27px sans-serif';
  // Keep the text left of the avatar seal, not merely inside the border.
  wrapCanvasText(context, text.certificateBody, 1080)
    .slice(0, 2)
    .forEach((line, index) => context.fillText(line, 196, 672 + index * 36));

  const metrics = [
    [formatNumber(contributor.mergedPullRequests, lang), text.mergedLabel],
    [formatNumber(contributor.commits, lang), 'COMMITS'],
  ];
  metrics.forEach(([value, label], index) => {
    const x = 196 + index * 500;
    context.fillStyle = '#f5f1e3';
    context.beginPath();
    context.roundRect(x, 746, 470, 142, 22);
    context.fill();
    context.fillStyle = '#1b2a24';
    context.font = '800 58px ui-monospace, monospace';
    context.fillText(value, x + 34, 818);
    context.fillStyle = '#8a6d18';
    context.font = '700 18px ui-monospace, monospace';
    context.fillText(label, x + 34, 854);
  });

  context.fillStyle = '#c9a227';
  context.beginPath();
  context.arc(1458, 540, 134, 0, Math.PI * 2);
  context.fill();
  context.save();
  context.beginPath();
  context.arc(1458, 540, 118, 0, Math.PI * 2);
  context.clip();
  if (avatar) {
    context.drawImage(avatar, 1340, 422, 236, 236);
  } else {
    context.fillStyle = '#fffdf6';
    context.fillRect(1340, 422, 236, 236);
    context.fillStyle = '#0a8f6b';
    context.font = '800 60px ui-monospace, monospace';
    context.textAlign = 'center';
    context.fillText(initials(contributor.login), 1458, 560);
    context.textAlign = 'left';
  }
  context.restore();

  context.fillStyle = '#8b8f8d';
  context.font = '500 19px ui-monospace, monospace';
  context.fillText(
    `t8y2/motty · motty.page · ${new Date().toISOString().slice(0, 10)}`,
    196,
    948,
  );
}

async function downloadCertificate(contributor: ContributorActivity, lang: Lang) {
  const canvas = document.createElement('canvas');
  canvas.width = 1800;
  canvas.height = 1120;
  const context = canvas.getContext('2d');
  if (!context) return;

  const [logo, avatar] = await Promise.all([loadImage('/icon-512.png'), loadImage(contributor.avatarUrl)]);

  let href: string;
  try {
    paintCertificate(context, contributor, lang, logo, avatar);
    href = canvas.toDataURL('image/png');
  } catch {
    // An avatar that answered without CORS headers taints the canvas; the
    // certificate is still worth exporting without it.
    context.clearRect(0, 0, canvas.width, canvas.height);
    paintCertificate(context, contributor, lang, logo, null);
    href = canvas.toDataURL('image/png');
  }

  const link = document.createElement('a');
  link.download = `motty-contributor-${contributor.login}.png`;
  link.href = href;
  link.click();
}

/** Lucide dropped brand icons, so the GitHub mark is inline. */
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
  const [certificateOpen, setCertificateOpen] = useState(false);
  const [directoryExpanded, setDirectoryExpanded] = useState(false);
  const claimButton = useRef<HTMLButtonElement>(null);
  const certificateDialog = useRef<HTMLElement>(null);
  const certificateWasOpen = useRef(false);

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
  const filtered = useMemo(() => {
    const normalized = query.trim().toLowerCase();
    if (!normalized) return data.contributors;
    return data.contributors.filter((contributor) => contributor.login.toLowerCase().includes(normalized));
  }, [data.contributors, query]);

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

  useEffect(() => {
    if (!certificateOpen) {
      // Closing returns focus to the control that opened the dialog, not to
      // whatever was under the pointer.
      if (certificateWasOpen.current) {
        certificateWasOpen.current = false;
        claimButton.current?.focus();
      }
      return;
    }
    certificateWasOpen.current = true;
    certificateDialog.current?.focus();
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setCertificateOpen(false);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [certificateOpen]);

  function signIn() {
    const returnTo = `${window.location.pathname}${window.location.search}`;
    window.location.assign(`/api/auth/github/start?returnTo=${encodeURIComponent(returnTo)}`);
  }

  async function signOut() {
    await fetch('/api/auth/logout', { method: 'POST', credentials: 'include' }).catch(() => undefined);
    setAuth({ status: 'signed-out' });
    setCertificateOpen(false);
  }

  return (
    <div className={styles.experience}>
      <section className={styles.hero}>
        <div className={styles.heroCopy}>
          <h1>{text.title}</h1>
          <p>{text.intro}</p>

          {auth.status === 'signed-out' ? (
            <button type="button" className={styles.githubButton} onClick={signIn}>
              <GithubMark /> {text.signIn}
            </button>
          ) : null}

          {auth.status === 'signed-in' ? (
            <div className={styles.verifiedPanel}>
              {/* eslint-disable-next-line @next/next/no-img-element */}
              <img src={auth.user.avatarUrl} alt="" width={48} height={48} />
              <div>
                <small>{text.signedInAs}</small>
                <strong>@{auth.user.login}</strong>
              </div>
              {verifiedContributor ? (
                <button ref={claimButton} type="button" onClick={() => setCertificateOpen(true)}>
                  <Award size={17} aria-hidden /> {text.claim}
                </button>
              ) : (
                <a href="https://github.com/t8y2/motty/issues/11" target="_blank" rel="noopener noreferrer">
                  {text.viewGuide}
                  <ExternalLink size={14} aria-hidden />
                </a>
              )}
              <button
                type="button"
                className={styles.logoutButton}
                onClick={signOut}
                aria-label={text.signOut}
              >
                <LogOut size={16} aria-hidden />
              </button>
            </div>
          ) : null}

          {auth.status === 'signed-in' && !verifiedContributor ? (
            <p className={styles.notEligible}>
              {text.notEligible}
              <br />
              {text.contributionCallout}
            </p>
          ) : null}
        </div>

        <div className={styles.heroCertificate}>
          <div className={styles.certificatePreview}>
            <div className={styles.previewTop}>
              <span>
                {/* eslint-disable-next-line @next/next/no-img-element */}
                <img src="/icon-512.png" alt="" aria-hidden width={28} height={28} />
                MOTTY
              </span>
              <ShieldCheck size={18} aria-hidden />
            </div>
            <small>{text.certificate}</small>
            <strong>@{verifiedContributor?.login ?? 'YOUR_NAME'}</strong>
            <p>{text.certificateBody}</p>
            <div className={styles.previewMetrics}>
              <div>
                <b>{verifiedContributor?.mergedPullRequests ?? '—'}</b>
                <span>{text.mergedLabel}</span>
              </div>
              <div>
                <b>{verifiedContributor?.commits ?? '—'}</b>
                <span>COMMITS</span>
              </div>
            </div>
            <div className={styles.previewSeal}>
              {verifiedContributor ? (
                // eslint-disable-next-line @next/next/no-img-element
                <img
                  src={verifiedContributor.avatarUrl}
                  alt={verifiedContributor.login}
                  width={92}
                  height={92}
                />
              ) : (
                <Award size={32} aria-hidden />
              )}
            </div>
          </div>
        </div>
      </section>

      <section className={styles.metrics}>
        <div>
          <strong>{formatNumber(data.contributors.length, lang)}</strong>
          <span>{text.contributors}</span>
        </div>
        <div>
          <strong>{formatNumber(mergedPullRequests, lang)}</strong>
          <span>{text.merged}</span>
        </div>
        <div>
          <strong>{formatNumber(commits, lang)}</strong>
          <span>{text.commits}</span>
        </div>
        <div>
          <strong>{formatNumber(data.stars, lang)}</strong>
          <span>{text.stars}</span>
        </div>
      </section>

      <section className={styles.directorySection}>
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
        {filtered.length > 0 ? (
          <div className={styles.directoryGrid} data-expanded={directoryExpanded || query.trim().length > 0}>
            {filtered.map((contributor) => (
              <a key={contributor.login} href={contributor.profileUrl} target="_blank" rel="noopener noreferrer">
                {/* eslint-disable-next-line @next/next/no-img-element */}
                <img src={contributor.avatarUrl} alt="" width={46} height={46} loading="lazy" />
                <span>
                  <strong>@{contributor.login}</strong>
                  <small>
                    {contributor.mergedPullRequests} {text.merged} · {contributor.commits} Commit
                  </small>
                </span>
                <ExternalLink size={15} aria-hidden />
              </a>
            ))}
          </div>
        ) : (
          <div className={styles.empty}>{text.noResults}</div>
        )}
        {filtered.length > 24 && query.trim().length === 0 ? (
          <button
            type="button"
            className={styles.directoryToggle}
            aria-expanded={directoryExpanded}
            onClick={() => setDirectoryExpanded((current) => !current)}
          >
            {directoryExpanded ? text.showLess : `${text.showAll} (${filtered.length})`}
          </button>
        ) : null}
      </section>

      {certificateOpen && verifiedContributor ? (
        <div
          className={styles.modalBackdrop}
          role="presentation"
          onMouseDown={(event) => {
            if (event.target === event.currentTarget) setCertificateOpen(false);
          }}
        >
          <section
            ref={certificateDialog}
            tabIndex={-1}
            className={styles.modal}
            role="dialog"
            aria-modal="true"
            aria-label={text.certificate}
          >
            <div className={styles.fullCertificate}>
              <div className={styles.previewTop}>
                <span>
                  {/* eslint-disable-next-line @next/next/no-img-element */}
                  <img src="/icon-512.png" alt="" aria-hidden width={30} height={30} />
                  MOTTY <span className={styles.tagline}>NATIVE SSH WORKSPACE</span>
                </span>
                <ShieldCheck size={20} aria-hidden />
              </div>
              <span className={styles.verifiedText}>{text.verified}</span>
              <small>{text.certificate}</small>
              <em>{text.awardedTo}</em>
              <h2>@{verifiedContributor.login}</h2>
              <p>{text.certificateBody}</p>
              <div className={styles.fullMetrics}>
                <div>
                  <b>{formatNumber(verifiedContributor.mergedPullRequests, lang)}</b>
                  <span>{text.mergedLabel}</span>
                </div>
                <div>
                  <b>{formatNumber(verifiedContributor.commits, lang)}</b>
                  <span>COMMITS</span>
                </div>
              </div>
              <div className={styles.fullSeal}>
                {/* eslint-disable-next-line @next/next/no-img-element */}
                <img
                  src={verifiedContributor.avatarUrl}
                  alt={verifiedContributor.login}
                  width={128}
                  height={128}
                />
              </div>
              <footer>
                <span>t8y2/motty</span>
                <span>motty.page</span>
              </footer>
            </div>
            <div className={styles.modalActions}>
              <button type="button" onClick={() => downloadCertificate(verifiedContributor, lang)}>
                <Download size={17} aria-hidden /> {text.download}
              </button>
              <button type="button" onClick={() => setCertificateOpen(false)}>
                {text.close}
              </button>
            </div>
          </section>
        </div>
      ) : null}
    </div>
  );
}
