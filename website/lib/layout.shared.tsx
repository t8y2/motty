import type { BaseLayoutProps } from 'fumadocs-ui/layouts/shared';
import { zhCN } from '@fumadocs/language/zh-cn';
import { uiTranslations } from 'fumadocs-ui/i18n';
import { i18n, resolveLang } from '@/lib/i18n';
import { StarPill } from '@/components/star-pill';

export const translations = i18n
  .translations()
  .extend(uiTranslations())
  .add({ en: { displayName: 'English' } })
  .preset('zh', zhCN())
  .add({ zh: { displayName: '简体中文' } });

function Logo() {
  return (
    <>
      {/* eslint-disable-next-line @next/next/no-img-element */}
      <img src="/logo-light.svg" alt="Motty" className="h-6 w-auto dark:hidden" />
      {/* eslint-disable-next-line @next/next/no-img-element */}
      <img src="/logo-dark.svg" alt="Motty" className="hidden h-6 w-auto dark:block" />
    </>
  );
}

export function baseOptions(locale: string, options: { starPill?: boolean } = {}): BaseLayoutProps {
  const lang = resolveLang(locale);
  const links: NonNullable<BaseLayoutProps['links']> = [
    {
      type: 'main',
      text: lang === 'zh' ? '文档' : 'Documentation',
      url: `/${lang}/docs`,
    },
    {
      type: 'main',
      text: lang === 'zh' ? '下载' : 'Download',
      url: `/${lang}/download`,
    },
    {
      type: 'main',
      text: lang === 'zh' ? '更新日志' : 'Changelog',
      url: `/${lang}/changelog`,
    },
    {
      type: 'main',
      text: lang === 'zh' ? '主题' : 'Themes',
      url: `/${lang}/themes`,
    },
    {
      type: 'main',
      text: lang === 'zh' ? '对比' : 'Compare',
      url: `/${lang}/compare`,
    },
    {
      type: 'main',
      text: lang === 'zh' ? '贡献者' : 'Contributors',
      url: `/${lang}/contributors`,
    },
  ];
  // The landing nav shows a star-count pill instead of the plain GitHub icon;
  // docs keep the icon so their header stays unchanged.
  if (options.starPill) {
    links.push({ type: 'custom', secondary: true, children: <StarPill /> });
  }

  return {
    nav: {
      title: <Logo />,
      url: `/${lang}`,
    },
    githubUrl: options.starPill ? undefined : 'https://github.com/t8y2/motty',
    links,
  };
}
