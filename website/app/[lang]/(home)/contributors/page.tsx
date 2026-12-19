import type { Metadata } from 'next';
import contributorSnapshot from '@/data/contributors.json';
import { ContributorsExperience } from '@/components/contributors/ContributorsExperience';
import { JsonLd } from '@/components/json-ld';
import type { ContributorActivityData } from '@/lib/contributorActivity';
import { i18n, resolveLang } from '@/lib/i18n';
import { alternates, openGraph, twitter, webPageJsonLd } from '@/lib/seo';

const pageCopy = {
  en: {
    title: 'Contributors',
    description:
      'The people building Motty: every merged pull request and commit on the wall, with a certificate from public GitHub activity.',
  },
  zh: {
    title: '贡献者',
    description: '共同建设 Motty 的开源贡献者，以及根据公开 GitHub 活动生成的贡献者证书。',
  },
};

export function generateStaticParams() {
  return i18n.languages.map((lang) => ({ lang }));
}

export async function generateMetadata({ params }: PageProps<'/[lang]/contributors'>): Promise<Metadata> {
  const { lang: raw } = await params;
  const lang = resolveLang(raw);
  const text = pageCopy[lang];
  const socialTitle = `${text.title} | Motty`;

  return {
    title: text.title,
    description: text.description,
    alternates: alternates(lang, '/contributors'),
    openGraph: openGraph(lang, '/contributors', socialTitle, text.description),
    twitter: twitter(socialTitle, text.description),
  };
}

export default async function Page({ params }: PageProps<'/[lang]/contributors'>) {
  const { lang: raw } = await params;
  const lang = resolveLang(raw);
  const text = pageCopy[lang];
  const data = contributorSnapshot as ContributorActivityData;

  return (
    <main className="flex-1">
      <JsonLd data={webPageJsonLd(lang, '/contributors', text.title, text.description)} />
      <ContributorsExperience data={data} lang={lang} />
    </main>
  );
}
