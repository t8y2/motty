import rawThemes from '@/data/themes.json';
import type { Locale } from '@/lib/seo';

export interface ThemeColors {
  shell: string;
  workspace: string;
  surface: string;
  text: string;
  muted: string;
  accent: string;
  border: string;
  hover: string;
  pressed: string;
  tab: string;
  tabHover: string;
  tabActive: string;
}

export interface ThemeVariant {
  colors: ThemeColors;
  opacity?: number;
}

export interface ThemeTemplate {
  schemaVersion: 1;
  code: string;
  name: Record<Locale, string>;
  description: Record<Locale, string>;
  author: string;
  tags: string[];
  dark: ThemeVariant;
  light: ThemeVariant;
}

export interface ThemeIndexEntry {
  code: string;
  name: Record<Locale, string>;
  description: Record<Locale, string>;
  author: string;
  tags: string[];
  url: string;
  preview: {
    dark: Pick<ThemeColors, 'shell' | 'workspace' | 'surface' | 'text' | 'accent'>;
    light: Pick<ThemeColors, 'shell' | 'workspace' | 'surface' | 'text' | 'accent'>;
  };
}

export const THEME_TEMPLATES: readonly ThemeTemplate[] = rawThemes as ThemeTemplate[];

export function getThemeByCode(code: string): ThemeTemplate | undefined {
  const normalized = code.trim().toLowerCase();
  return THEME_TEMPLATES.find((item) => item.code === normalized);
}

export function buildThemeIndex() {
  const themes: ThemeIndexEntry[] = THEME_TEMPLATES.map((theme) => ({
    code: theme.code,
    name: theme.name,
    description: theme.description,
    author: theme.author,
    tags: theme.tags,
    url: `/themes/${theme.code}.json`,
    preview: {
      dark: {
        shell: theme.dark.colors.shell,
        workspace: theme.dark.colors.workspace,
        surface: theme.dark.colors.surface,
        text: theme.dark.colors.text,
        accent: theme.dark.colors.accent,
      },
      light: {
        shell: theme.light.colors.shell,
        workspace: theme.light.colors.workspace,
        surface: theme.light.colors.surface,
        text: theme.light.colors.text,
        accent: theme.light.colors.accent,
      },
    },
  }));
  return {
    schemaVersion: 1 as const,
    themes,
  };
}

export const themesCopy: Record<
  Locale,
  {
    title: string;
    heading: string;
    description: string;
    howToTitle: string;
    steps: readonly string[];
    searchPlaceholder: string;
    countLabel: (shown: number, total: number) => string;
    allTags: string;
    modeSplit: string;
    modeDark: string;
    modeLight: string;
    darkLabel: string;
    lightLabel: string;
    codeLabel: string;
    copyCode: string;
    copied: string;
    previewButton: string;
    hostsView: string;
    terminalView: string;
    closePreview: string;
    tokensTitle: string;
    swatchHint: string;
    emptyState: string;
    tagLabels: Record<string, string>;
    tokenLabels: Record<keyof ThemeColors, string>;
  }
> = {
  zh: {
    title: '主题模板 — Motty',
    heading: '主题模板',
    description: '涵盖主流软件暗色、护眼浅色、个性风格与经典终端配色，每套均包含深色与浅色双模式。复制主题码即可在 Motty 一键导入并自由微调。',
    howToTitle: '如何使用主题码',
    steps: [
      '在下方挑选模板，可对比深/浅模式或点击「大图预览」查看主机页与终端页效果。',
      '点击「复制主题码」（如 linear-obsidian、tycoon-gold、nord），也可点击色块单独复制色值。',
      '打开 Motty「设置 → 主题 → 自定义」，粘贴主题码并点击「导入」。',
    ],
    searchPlaceholder: '搜索模板名称、主题码或风格（如 linear、土豪金、赛博、nord）...',
    countLabel: (shown, total) => (shown === total ? `共 ${total} 套模板` : `显示 ${shown} / ${total} 套`),
    allTags: '全部',
    modeSplit: '双模式对比',
    modeDark: '仅深色',
    modeLight: '仅浅色',
    darkLabel: '深色',
    lightLabel: '浅色',
    codeLabel: '主题码',
    copyCode: '复制主题码',
    copied: '已复制',
    previewButton: '大图预览',
    hostsView: '主机页',
    terminalView: '终端页',
    closePreview: '关闭',
    tokensTitle: '12 项界面色值（点击任意色块复制）',
    swatchHint: '点击色块复制',
    emptyState: '没有匹配的主题模板，试试清空筛选条件。',
    tagLabels: {
      modern: '现代软件',
      classic: '经典配色',
      fun: '个性抽象',
      popular: '热门',
      minimal: '极简',
      cool: '冷色',
      warm: '暖色',
      pastel: '柔和',
      cozy: '舒适',
      vibrant: '鲜明',
      retro: '复古',
      'eye-care': '护眼',
      nature: '自然',
    },
    tokenLabels: {
      shell: '标题栏/侧栏',
      workspace: '工作区',
      surface: '面板/卡片',
      text: '正文文字',
      muted: '次要文字',
      accent: '强调色',
      border: '边框',
      hover: '悬停态',
      pressed: '按下态',
      tab: '标签页',
      tabHover: '悬停标签',
      tabActive: '活动标签',
    },
  },
  en: {
    title: 'Theme Templates — Motty',
    heading: 'Theme Templates',
    description:
      'Modern app darks, eye-care lights, expressive styles, and classic palettes — each with paired Dark & Light modes. Copy a theme code to import directly into Motty.',
    howToTitle: 'How to apply a theme code',
    steps: [
      'Browse templates below, compare Dark & Light modes, or open full preview for Hosts & Terminal views.',
      'Click "Copy code" (e.g. linear-obsidian, tycoon-gold, nord), or click any color swatch to copy its hex.',
      'Open Motty Settings → Theme → Custom, paste the code, and click Import.',
    ],
    searchPlaceholder: 'Search by name, code, or style (e.g. linear, gold, cyberpunk, nord)...',
    countLabel: (shown, total) => (shown === total ? `${total} templates` : `${shown} of ${total}`),
    allTags: 'All',
    modeSplit: 'Side by side',
    modeDark: 'Dark',
    modeLight: 'Light',
    darkLabel: 'Dark',
    lightLabel: 'Light',
    codeLabel: 'Code',
    copyCode: 'Copy code',
    copied: 'Copied',
    previewButton: 'Preview',
    hostsView: 'Hosts',
    terminalView: 'Terminal',
    closePreview: 'Close',
    tokensTitle: '12 Interface Color Tokens (click to copy hex)',
    swatchHint: 'Click swatch to copy',
    emptyState: 'No matching theme templates. Try clearing your filter.',
    tagLabels: {
      modern: 'Modern Apps',
      classic: 'Classic',
      fun: 'Expressive',
      popular: 'Popular',
      minimal: 'Minimal',
      cool: 'Cool',
      warm: 'Warm',
      pastel: 'Pastel',
      cozy: 'Cozy',
      vibrant: 'Vibrant',
      retro: 'Retro',
      'eye-care': 'Eye-care',
      nature: 'Nature',
    },
    tokenLabels: {
      shell: 'Titlebar & Sidebar',
      workspace: 'Workspace',
      surface: 'Panels & Cards',
      text: 'Primary Text',
      muted: 'Secondary Text',
      accent: 'Accent',
      border: 'Border',
      hover: 'Hover',
      pressed: 'Pressed',
      tab: 'Tab',
      tabHover: 'Tab Hover',
      tabActive: 'Active Tab',
    },
  },
};
