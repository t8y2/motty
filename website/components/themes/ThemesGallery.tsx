'use client';

import { useEffect, useMemo, useState } from 'react';
import { Check, Columns2, Copy, Expand, Moon, Search, Server, Sun, Terminal, X } from 'lucide-react';
import type { Locale } from '@/lib/seo';
import type { ThemeColors, ThemeTemplate } from '@/lib/themes';
import { themesCopy } from '@/lib/themes';

type PreviewMode = 'split' | 'dark' | 'light';
type ModalView = 'hosts' | 'terminal';

const SWATCH_KEYS: readonly (keyof ThemeColors)[] = [
  'shell',
  'workspace',
  'surface',
  'accent',
  'text',
  'border',
];

const ALL_TOKEN_KEYS: readonly (keyof ThemeColors)[] = [
  'shell',
  'workspace',
  'surface',
  'text',
  'muted',
  'accent',
  'border',
  'hover',
  'pressed',
  'tab',
  'tabHover',
  'tabActive',
];

const TAG_ORDER = [
  'modern',
  'classic',
  'fun',
  'popular',
  'eye-care',
  'minimal',
  'cool',
  'warm',
  'vibrant',
  'nature',
  'retro',
  'pastel',
  'cozy',
];

function contrastText(hex: string): string {
  const n = parseInt(hex.slice(1), 16);
  const r = (n >> 16) & 255;
  const g = (n >> 8) & 255;
  const b = n & 255;
  const yiq = (r * 299 + g * 587 + b * 114) / 1000;
  return yiq >= 150 ? '#111111' : '#FFFFFF';
}

function MiniWorkbenchPreview({
  colors,
  modeLabel,
}: {
  colors: ThemeColors;
  modeLabel: string;
}) {
  const onAccent = contrastText(colors.accent);
  return (
    <div
      className="overflow-hidden rounded-xl border text-[10px] leading-none shadow-sm select-none"
      style={{
        backgroundColor: colors.shell,
        borderColor: colors.border,
        color: colors.text,
      }}
    >
      {/* Window titlebar & tabs */}
      <div
        className="flex items-center justify-between gap-1.5 border-b px-2 py-1.5"
        style={{ backgroundColor: colors.shell, borderColor: colors.border }}
      >
        <div className="flex min-w-0 items-center gap-1">
          <span
            className="inline-flex min-w-0 items-center gap-1 truncate rounded px-1.5 py-0.5 font-medium"
            style={{ backgroundColor: colors.tabActive, color: colors.text }}
          >
            <span className="size-1.5 shrink-0 rounded-full" style={{ backgroundColor: colors.accent }} />
            <span className="truncate">prod-01</span>
          </span>
          <span
            className="hidden items-center rounded px-1.5 py-0.5 sm:inline-flex"
            style={{ backgroundColor: colors.tab, color: colors.muted }}
          >
            sftp
          </span>
        </div>
        <span
          className="shrink-0 rounded px-1.5 py-0.5 text-[9px] font-medium"
          style={{ backgroundColor: colors.surface, color: colors.muted }}
        >
          {modeLabel}
        </span>
      </div>

      {/* Sidebar + Workspace */}
      <div className="grid grid-cols-[34px_1fr]" style={{ backgroundColor: colors.workspace }}>
        <div
          className="flex flex-col gap-1.5 border-r p-1.5"
          style={{ backgroundColor: colors.shell, borderColor: colors.border }}
        >
          <div className="h-1.5 w-full rounded-sm" style={{ backgroundColor: colors.accent, opacity: 0.9 }} />
          <div className="h-1.5 w-4/5 rounded-sm" style={{ backgroundColor: colors.hover }} />
          <div className="h-1.5 w-3/5 rounded-sm" style={{ backgroundColor: colors.surface }} />
          <div className="mt-auto h-1.5 w-4/5 rounded-sm" style={{ backgroundColor: colors.pressed }} />
        </div>

        <div className="min-w-0 flex flex-col gap-1.5 p-2">
          <div
            className="flex items-center justify-between gap-1.5 rounded-lg border px-2 py-1.5"
            style={{ backgroundColor: colors.surface, borderColor: colors.border }}
          >
            <div className="min-w-0 flex flex-col gap-1">
              <span className="truncate font-mono text-[9px] font-medium" style={{ color: colors.text }}>
                ops@10.0.4.12
              </span>
              <span className="truncate text-[8px]" style={{ color: colors.muted }}>
                18 ms
              </span>
            </div>
            <span
              className="shrink-0 rounded px-1.5 py-0.5 text-[8px] font-semibold"
              style={{
                backgroundColor: colors.accent,
                color: onAccent,
              }}
            >
              Run
            </span>
          </div>

          <div className="flex items-center gap-1.5">
            <span
              className="h-1.5 flex-1 rounded-sm"
              style={{ backgroundColor: colors.text, opacity: 0.78 }}
            />
            <span
              className="h-1.5 w-8 rounded-sm"
              style={{ backgroundColor: colors.muted, opacity: 0.65 }}
            />
          </div>
          <div className="flex items-center gap-1.5">
            <span
              className="h-1.5 w-7 rounded-sm"
              style={{ backgroundColor: colors.accent, opacity: 0.9 }}
            />
            <span
              className="h-1.5 flex-1 rounded-sm"
              style={{ backgroundColor: colors.surface }}
            />
          </div>
        </div>
      </div>
    </div>
  );
}

function FullWorkbenchPreview({
  colors,
  view,
  lang,
}: {
  colors: ThemeColors;
  view: ModalView;
  lang: Locale;
}) {
  const onAccent = contrastText(colors.accent);
  const hosts = [
    { name: 'prod-k8s-01', addr: 'root@10.0.12.18:22', tag: 'SSH · 12 ms' },
    { name: 'db-primary-hz', addr: 'ops@10.0.12.42:22', tag: 'SSH · 19 ms' },
    { name: 'gpu-worker-04', addr: 'admin@172.18.4.9:22', tag: 'SFTP' },
    { name: 'win-jump-rdp', addr: 'rdp@10.0.88.5:3389', tag: 'RDP' },
  ];

  return (
    <div
      className="overflow-hidden rounded-2xl border shadow-lg select-none"
      style={{
        backgroundColor: colors.shell,
        borderColor: colors.border,
        color: colors.text,
      }}
    >
      {/* Titlebar */}
      <div
        className="flex items-center justify-between gap-3 border-b px-3 py-2.5 text-xs"
        style={{ backgroundColor: colors.shell, borderColor: colors.border }}
      >
        <div className="flex items-center gap-2 overflow-hidden">
          <span
            className="grid size-6 shrink-0 place-items-center rounded-md font-mono text-xs font-bold"
            style={{ backgroundColor: colors.accent, color: onAccent }}
          >
            M
          </span>
          <span
            className="inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 font-medium"
            style={{
              backgroundColor: view === 'hosts' ? colors.tabActive : colors.tab,
              color: view === 'hosts' ? colors.text : colors.muted,
            }}
          >
            <Server className="size-3" />
            {lang === 'zh' ? '主机' : 'Hosts'}
          </span>
          <span
            className="inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 font-medium"
            style={{
              backgroundColor: view === 'terminal' ? colors.tabActive : colors.tab,
              color: view === 'terminal' ? colors.text : colors.muted,
            }}
          >
            <span className="size-1.5 rounded-full" style={{ backgroundColor: colors.accent }} />
            prod-k8s-01
          </span>
          <span
            className="hidden items-center gap-1.5 rounded-md px-2.5 py-1 sm:inline-flex"
            style={{ backgroundColor: colors.tabHover, color: colors.muted }}
          >
            db-primary-hz
          </span>
        </div>

        <div className="flex items-center gap-1.5">
          {['⇅', '✦', '>_', '⚙'].map((glyph) => (
            <span
              key={glyph}
              className="grid size-6 place-items-center rounded-md text-[11px]"
              style={{ backgroundColor: colors.surface, color: colors.muted }}
            >
              {glyph}
            </span>
          ))}
        </div>
      </div>

      {/* Body */}
      <div className="grid min-h-[250px] grid-cols-[148px_1fr]" style={{ backgroundColor: colors.workspace }}>
        {/* Left Nav Rail */}
        <aside
          className="flex flex-col gap-1 border-r p-2.5 text-xs"
          style={{ backgroundColor: colors.shell, borderColor: colors.border }}
        >
          {(lang === 'zh'
            ? ['全部主机', '生产集群', '测试环境', '端口转发', '快捷命令', '密钥库']
            : ['All Hosts', 'Production', 'Staging', 'Port Forward', 'Snippets', 'Keys']
          ).map((item, idx) => (
            <div
              key={item}
              className="flex items-center justify-between rounded-lg px-2.5 py-1.5"
              style={{
                backgroundColor: idx === 0 ? colors.hover : idx === 1 ? colors.pressed : 'transparent',
                color: idx === 0 ? colors.text : colors.muted,
                fontWeight: idx === 0 ? 600 : 400,
              }}
            >
              <span className="truncate">{item}</span>
              {idx === 0 && (
                <span className="size-1.5 shrink-0 rounded-full" style={{ backgroundColor: colors.accent }} />
              )}
            </div>
          ))}
        </aside>

        {/* Main Workspace */}
        {view === 'hosts' ? (
          <div className="flex flex-col gap-3 p-4">
            <div className="flex items-center justify-between gap-2">
              <div
                className="flex flex-1 items-center gap-2 rounded-lg border px-3 py-1.5 text-xs"
                style={{ backgroundColor: colors.surface, borderColor: colors.border, color: colors.muted }}
              >
                <Search className="size-3.5 shrink-0" />
                <span className="truncate">
                  {lang === 'zh' ? '搜索主机或输入 user@host 快速连接...' : 'Search hosts or type user@host...'}
                </span>
              </div>
              <span
                className="shrink-0 rounded-lg px-3 py-1.5 text-xs font-semibold"
                style={{ backgroundColor: colors.accent, color: onAccent }}
              >
                {lang === 'zh' ? '+ 新建主机' : '+ New Host'}
              </span>
            </div>

            <div className="grid gap-2.5 sm:grid-cols-2">
              {hosts.map((h, idx) => (
                <div
                  key={h.name}
                  className="rounded-xl border p-3"
                  style={{
                    backgroundColor: idx === 0 ? colors.hover : colors.surface,
                    borderColor: idx === 0 ? colors.accent : colors.border,
                  }}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate text-xs font-semibold" style={{ color: colors.text }}>
                      {h.name}
                    </span>
                    <span
                      className="shrink-0 rounded px-1.5 py-0.5 font-mono text-[10px]"
                      style={{ backgroundColor: colors.workspace, color: colors.accent }}
                    >
                      {h.tag}
                    </span>
                  </div>
                  <div className="mt-1.5 truncate font-mono text-[11px]" style={{ color: colors.muted }}>
                    {h.addr}
                  </div>
                </div>
              ))}
            </div>
          </div>
        ) : (
          <div className="flex flex-col justify-between p-4 font-mono text-xs leading-relaxed">
            <div className="space-y-1.5">
              <div>
                <span style={{ color: colors.accent }}>ops@prod-k8s-01</span>
                <span style={{ color: colors.muted }}>:~/deploy$ </span>
                <span style={{ color: colors.text }}>kubectl get pods -n motty</span>
              </div>
              <div style={{ color: colors.muted }}>NAME &nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;READY &nbsp;STATUS &nbsp;&nbsp;&nbsp;AGE</div>
              <div style={{ color: colors.text }}>motty-relay-7d9f8 &nbsp;&nbsp;1/1 &nbsp;&nbsp;&nbsp;Running &nbsp;&nbsp;14d</div>
              <div style={{ color: colors.text }}>nginx-edge-4bc12 &nbsp;&nbsp;&nbsp;1/1 &nbsp;&nbsp;&nbsp;Running &nbsp;&nbsp;14d</div>
              <div className="pt-1">
                <span style={{ color: colors.accent }}>ops@prod-k8s-01</span>
                <span style={{ color: colors.muted }}>:~/deploy$ </span>
                <span
                  className="inline-block h-3.5 w-1.5 align-middle"
                  style={{ backgroundColor: colors.accent }}
                />
              </div>
            </div>
            <div
              className="mt-4 flex items-center justify-between rounded-lg border px-3 py-1.5 text-[11px]"
              style={{ backgroundColor: colors.surface, borderColor: colors.border, color: colors.muted }}
            >
              <span>SSH-2.0 · Ed25519 · UTF-8</span>
              <span style={{ color: colors.accent }}>12 ms · 0% loss</span>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

export function ThemesGallery({
  lang,
  themes,
}: {
  lang: Locale;
  themes: readonly ThemeTemplate[];
}) {
  const copy = themesCopy[lang];
  const [query, setQuery] = useState('');
  const [selectedTag, setSelectedTag] = useState<string>('all');
  const [previewMode, setPreviewMode] = useState<PreviewMode>('split');
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [modalTheme, setModalTheme] = useState<ThemeTemplate | null>(null);
  const [modalVariant, setModalVariant] = useState<'dark' | 'light'>('dark');
  const [modalView, setModalView] = useState<ModalView>('hosts');

  useEffect(() => {
    if (!modalTheme) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setModalTheme(null);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [modalTheme]);

  const allTags = useMemo(() => {
    const present = new Set<string>();
    for (const theme of themes) {
      for (const tag of theme.tags) present.add(tag);
    }
    const ordered = TAG_ORDER.filter((tag) => present.has(tag));
    for (const tag of present) {
      if (!ordered.includes(tag)) ordered.push(tag);
    }
    return ordered;
  }, [themes]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return themes.filter((theme) => {
      if (selectedTag !== 'all' && !theme.tags.includes(selectedTag)) {
        return false;
      }
      if (!q) return true;
      const haystack = [
        theme.code,
        theme.name.en,
        theme.name.zh,
        theme.description.en,
        theme.description.zh,
        ...theme.tags,
        ...theme.tags.map((tag) => copy.tagLabels[tag] ?? tag),
      ]
        .join(' ')
        .toLowerCase();
      return haystack.includes(q);
    });
  }, [themes, query, selectedTag, copy.tagLabels]);

  async function copyText(key: string, text: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      window.setTimeout(() => {
        setCopiedKey((current) => (current === key ? null : current));
      }, 1600);
    } catch {
      // Clipboard API may be unavailable in restricted contexts.
    }
  }

  return (
    <div className="space-y-5">
      {/* Quick usage strip */}
      <section className="rounded-2xl border bg-fd-card p-5">
        <h2 className="text-sm font-semibold text-fd-foreground">{copy.howToTitle}</h2>
        <ol className="mt-3 grid gap-3 text-sm text-fd-muted-foreground sm:grid-cols-3">
          {copy.steps.map((step, index) => (
            <li key={step} className="flex items-start gap-2.5">
              <span className="mt-0.5 inline-flex size-5 shrink-0 items-center justify-center rounded-full border bg-fd-background font-mono text-xs font-medium text-fd-foreground">
                {index + 1}
              </span>
              <span>{step}</span>
            </li>
          ))}
        </ol>
      </section>

      {/* Toolbar: search + preview mode */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="relative flex-1 sm:max-w-md">
          <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-fd-muted-foreground" />
          <input
            type="search"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder={copy.searchPlaceholder}
            className="w-full rounded-xl border bg-fd-card py-2 pr-3 pl-9 text-sm text-fd-foreground placeholder:text-fd-muted-foreground focus:outline-none focus:ring-2 focus:ring-fd-ring"
          />
        </div>

        <div className="flex items-center justify-between gap-3 sm:justify-end">
          <span className="text-xs text-fd-muted-foreground">
            {copy.countLabel(filtered.length, themes.length)}
          </span>
          <div className="inline-flex rounded-xl border bg-fd-card p-1 text-xs font-medium">
            {(
              [
                { id: 'split', label: copy.modeSplit, Icon: Columns2 },
                { id: 'dark', label: copy.modeDark, Icon: Moon },
                { id: 'light', label: copy.modeLight, Icon: Sun },
              ] as const
            ).map(({ id, label, Icon }) => {
              const active = previewMode === id;
              return (
                <button
                  key={id}
                  type="button"
                  onClick={() => setPreviewMode(id)}
                  className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1.5 transition-colors ${
                    active
                      ? 'bg-fd-primary text-fd-primary-foreground'
                      : 'text-fd-muted-foreground hover:text-fd-foreground'
                  }`}
                >
                  <Icon className="size-3.5" />
                  <span>{label}</span>
                </button>
              );
            })}
          </div>
        </div>
      </div>

      {/* Tag pills */}
      <div className="flex flex-wrap gap-2">
        <button
          type="button"
          onClick={() => setSelectedTag('all')}
          className={`rounded-full border px-3 py-1 text-xs font-medium transition-colors ${
            selectedTag === 'all'
              ? 'border-fd-primary bg-fd-primary text-fd-primary-foreground'
              : 'bg-fd-card text-fd-muted-foreground hover:text-fd-foreground'
          }`}
        >
          {copy.allTags}
        </button>
        {allTags.map((tag) => {
          const active = selectedTag === tag;
          return (
            <button
              key={tag}
              type="button"
              onClick={() => setSelectedTag(tag)}
              className={`rounded-full border px-3 py-1 text-xs font-medium transition-colors ${
                active
                  ? 'border-fd-primary bg-fd-primary text-fd-primary-foreground'
                  : 'bg-fd-card text-fd-muted-foreground hover:text-fd-foreground'
              }`}
            >
              {copy.tagLabels[tag] ?? tag}
            </button>
          );
        })}
      </div>

      {/* Cards grid (adaptive auto-fill: 1 / 2 / 3 / 4 columns depending on viewport & preview mode) */}
      {filtered.length === 0 ? (
        <div className="rounded-2xl border bg-fd-card px-6 py-12 text-center text-sm text-fd-muted-foreground">
          {copy.emptyState}
        </div>
      ) : (
        <div
          className={`grid gap-4 ${
            previewMode === 'split'
              ? 'grid-cols-[repeat(auto-fill,minmax(min(100%,350px),1fr))]'
              : 'grid-cols-[repeat(auto-fill,minmax(min(100%,285px),1fr))]'
          }`}
        >
          {filtered.map((theme) => {
            const isCopied = copiedKey === `code:${theme.code}`;
            return (
              <article
                key={theme.code}
                className="flex flex-col rounded-2xl border bg-fd-card p-4 transition-colors hover:border-fd-foreground/25"
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <h3 className="truncate text-base font-semibold tracking-tight text-fd-foreground">
                      {theme.name[lang]}
                    </h3>
                    <p className="mt-1 line-clamp-2 text-xs leading-relaxed text-fd-muted-foreground">
                      {theme.description[lang]}
                    </p>
                  </div>

                  <div className="flex shrink-0 items-center gap-1">
                    {theme.tags.slice(0, 2).map((tag) => (
                      <span
                        key={tag}
                        className="rounded-md border bg-fd-background px-1.5 py-0.5 text-[10px] text-fd-muted-foreground"
                      >
                        {copy.tagLabels[tag] ?? tag}
                      </span>
                    ))}
                  </div>
                </div>

                {/* Live previews */}
                <div
                  className={`mt-3 grid gap-2.5 ${
                    previewMode === 'split' ? 'grid-cols-2' : 'grid-cols-1'
                  }`}
                >
                  {(previewMode === 'split' || previewMode === 'dark') && (
                    <MiniWorkbenchPreview colors={theme.dark.colors} modeLabel={copy.darkLabel} />
                  )}
                  {(previewMode === 'split' || previewMode === 'light') && (
                    <MiniWorkbenchPreview colors={theme.light.colors} modeLabel={copy.lightLabel} />
                  )}
                </div>

                {/* Swatches + Actions bar */}
                <div className="mt-auto pt-3.5">
                  <div className="flex items-center justify-between gap-2 border-t pt-3">
                    <div className="flex items-center gap-2">
                      <div className="flex items-center gap-1" aria-label={copy.darkLabel}>
                        {SWATCH_KEYS.map((key) => {
                          const hex = theme.dark.colors[key];
                          const id = `sw:${theme.code}:d:${key}`;
                          return (
                            <button
                              key={id}
                              type="button"
                              onClick={() => copyText(id, hex)}
                              title={`${copy.darkLabel} · ${copy.tokenLabels[key]}: ${hex} (${copy.swatchHint})`}
                              className="size-3 rounded-full border border-black/15 transition-transform hover:scale-125 dark:border-white/20"
                              style={{ backgroundColor: hex }}
                            />
                          );
                        })}
                      </div>
                      <span className="text-[10px] text-fd-muted-foreground/50">/</span>
                      <div className="flex items-center gap-1" aria-label={copy.lightLabel}>
                        {SWATCH_KEYS.map((key) => {
                          const hex = theme.light.colors[key];
                          const id = `sw:${theme.code}:l:${key}`;
                          return (
                            <button
                              key={id}
                              type="button"
                              onClick={() => copyText(id, hex)}
                              title={`${copy.lightLabel} · ${copy.tokenLabels[key]}: ${hex} (${copy.swatchHint})`}
                              className="size-3 rounded-full border border-black/15 transition-transform hover:scale-125 dark:border-white/20"
                              style={{ backgroundColor: hex }}
                            />
                          );
                        })}
                      </div>
                    </div>

                    <button
                      type="button"
                      onClick={() => {
                        setModalTheme(theme);
                        setModalVariant(previewMode === 'light' ? 'light' : 'dark');
                        setModalView('hosts');
                      }}
                      className="inline-flex shrink-0 items-center gap-1 rounded-md border bg-fd-background px-2 py-1 text-[11px] font-medium text-fd-foreground transition-colors hover:bg-fd-accent"
                    >
                      <Expand className="size-3" />
                      <span>{copy.previewButton}</span>
                    </button>
                  </div>

                  <div className="mt-2.5 flex items-center justify-between gap-2">
                    <span className="inline-flex min-w-0 items-center gap-1.5 rounded-lg border bg-fd-background px-2 py-1 text-xs">
                      <span className="shrink-0 text-[11px] text-fd-muted-foreground">{copy.codeLabel}</span>
                      <code className="truncate font-mono text-[11px] font-semibold text-fd-foreground">
                        {theme.code}
                      </code>
                    </span>
                    <button
                      type="button"
                      onClick={() => copyText(`code:${theme.code}`, theme.code)}
                      className="inline-flex shrink-0 items-center gap-1.5 rounded-lg border bg-fd-primary px-2.5 py-1 text-xs font-medium text-fd-primary-foreground transition-opacity hover:opacity-90"
                    >
                      {isCopied ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
                      <span>{isCopied ? copy.copied : copy.copyCode}</span>
                    </button>
                  </div>
                </div>
              </article>
            );
          })}
        </div>
      )}

      {/* Full Preview Modal */}
      {modalTheme && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-xs"
          onClick={() => setModalTheme(null)}
        >
          <div
            className="max-h-[90vh] w-full max-w-4xl overflow-y-auto rounded-2xl border bg-fd-card p-5 shadow-2xl sm:p-6"
            onClick={(event) => event.stopPropagation()}
          >
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div>
                <h2 className="text-xl font-semibold tracking-tight text-fd-foreground">
                  {modalTheme.name[lang]}
                </h2>
                <p className="mt-1 text-sm text-fd-muted-foreground">{modalTheme.description[lang]}</p>
              </div>
              <button
                type="button"
                onClick={() => setModalTheme(null)}
                aria-label={copy.closePreview}
                className="inline-flex size-8 items-center justify-center rounded-lg border bg-fd-background text-fd-muted-foreground hover:text-fd-foreground"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="mt-4 flex flex-wrap items-center justify-between gap-3">
              <div className="flex flex-wrap items-center gap-2">
                <div className="inline-flex rounded-xl border bg-fd-background p-1 text-xs font-medium">
                  <button
                    type="button"
                    onClick={() => setModalVariant('dark')}
                    className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 transition-colors ${
                      modalVariant === 'dark'
                        ? 'bg-fd-primary text-fd-primary-foreground'
                        : 'text-fd-muted-foreground hover:text-fd-foreground'
                    }`}
                  >
                    <Moon className="size-3.5" />
                    <span>{copy.darkLabel}</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => setModalVariant('light')}
                    className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 transition-colors ${
                      modalVariant === 'light'
                        ? 'bg-fd-primary text-fd-primary-foreground'
                        : 'text-fd-muted-foreground hover:text-fd-foreground'
                    }`}
                  >
                    <Sun className="size-3.5" />
                    <span>{copy.lightLabel}</span>
                  </button>
                </div>

                <div className="inline-flex rounded-xl border bg-fd-background p-1 text-xs font-medium">
                  <button
                    type="button"
                    onClick={() => setModalView('hosts')}
                    className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 transition-colors ${
                      modalView === 'hosts'
                        ? 'bg-fd-primary text-fd-primary-foreground'
                        : 'text-fd-muted-foreground hover:text-fd-foreground'
                    }`}
                  >
                    <Server className="size-3.5" />
                    <span>{copy.hostsView}</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => setModalView('terminal')}
                    className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 transition-colors ${
                      modalView === 'terminal'
                        ? 'bg-fd-primary text-fd-primary-foreground'
                        : 'text-fd-muted-foreground hover:text-fd-foreground'
                    }`}
                  >
                    <Terminal className="size-3.5" />
                    <span>{copy.terminalView}</span>
                  </button>
                </div>
              </div>

              <div className="flex items-center gap-2">
                <span className="inline-flex items-center gap-1.5 rounded-lg border bg-fd-background px-2.5 py-1 text-xs">
                  <span className="text-fd-muted-foreground">{copy.codeLabel}</span>
                  <code className="font-mono font-semibold text-fd-foreground">{modalTheme.code}</code>
                </span>
                <button
                  type="button"
                  onClick={() => copyText(`modal:${modalTheme.code}`, modalTheme.code)}
                  className="inline-flex items-center gap-1.5 rounded-lg border bg-fd-primary px-3 py-1.5 text-xs font-medium text-fd-primary-foreground transition-opacity hover:opacity-90"
                >
                  {copiedKey === `modal:${modalTheme.code}` ? (
                    <Check className="size-3.5" />
                  ) : (
                    <Copy className="size-3.5" />
                  )}
                  <span>{copiedKey === `modal:${modalTheme.code}` ? copy.copied : copy.copyCode}</span>
                </button>
              </div>
            </div>

            <div className="mt-4">
              <FullWorkbenchPreview
                colors={modalTheme[modalVariant].colors}
                view={modalView}
                lang={lang}
              />
            </div>

            {/* 12 clickable color tokens */}
            <div className="mt-5">
              <h3 className="text-xs font-semibold text-fd-muted-foreground">{copy.tokensTitle}</h3>
              <div className="mt-2.5 grid grid-cols-2 gap-2 sm:grid-cols-3 md:grid-cols-4">
                {ALL_TOKEN_KEYS.map((key) => {
                  const hex = modalTheme[modalVariant].colors[key];
                  const id = `tok:${modalTheme.code}:${modalVariant}:${key}`;
                  const done = copiedKey === id;
                  return (
                    <button
                      key={id}
                      type="button"
                      onClick={() => copyText(id, hex)}
                      className="flex items-center gap-2.5 rounded-xl border bg-fd-background px-2.5 py-2 text-left transition-colors hover:border-fd-foreground/30"
                    >
                      <span
                        className="size-6 shrink-0 rounded-md border border-black/15 dark:border-white/20"
                        style={{ backgroundColor: hex }}
                      />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate text-[11px] text-fd-muted-foreground">
                          {copy.tokenLabels[key]}
                        </span>
                        <span className="block font-mono text-xs font-medium text-fd-foreground">
                          {done ? copy.copied : hex}
                        </span>
                      </span>
                    </button>
                  );
                })}
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
