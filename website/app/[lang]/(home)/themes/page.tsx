import type { Metadata } from 'next';
import { ThemesGallery } from '@/components/themes/ThemesGallery';
import { i18n, resolveLang } from '@/lib/i18n';
import { alternates, openGraph, twitter } from '@/lib/seo';
import { THEME_TEMPLATES, themesCopy } from '@/lib/themes';

export function generateStaticParams() {
  return i18n.languages.map((lang) => ({ lang }));
}

export async function generateMetadata({ params }: PageProps<'/[lang]/themes'>): Promise<Metadata> {
  const { lang: raw } = await params;
  const lang = resolveLang(raw);
  const c = themesCopy[lang];

  return {
    title: { absolute: c.title },
    description: c.description,
    alternates: alternates(lang, '/themes'),
    openGraph: openGraph(lang, '/themes', c.title, c.description),
    twitter: twitter(c.title, c.description),
  };
}

export default async function Page({ params }: PageProps<'/[lang]/themes'>) {
  const { lang: raw } = await params;
  const lang = resolveLang(raw);
  const c = themesCopy[lang];

  return (
    <main className="mx-auto w-full max-w-[1440px] flex-1 px-4 pt-6 pb-16 sm:px-6 lg:px-8">
      <h1 className="sr-only">{c.heading}</h1>
      <ThemesGallery lang={lang} themes={THEME_TEMPLATES} />
    </main>
  );
}
