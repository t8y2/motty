import { THEME_TEMPLATES, getThemeByCode } from '@/lib/themes';

export const dynamic = 'force-static';

export function generateStaticParams() {
  return THEME_TEMPLATES.map((theme) => ({
    code: `${theme.code}.json`,
  }));
}

export async function GET(_request: Request, context: { params: Promise<{ code: string }> }) {
  const { code: raw } = await context.params;
  const slug = raw.endsWith('.json') ? raw.slice(0, -'.json'.length) : raw;
  const theme = getThemeByCode(slug);
  if (!theme) {
    return new Response(JSON.stringify({ error: 'Theme not found' }), {
      status: 404,
      headers: { 'content-type': 'application/json; charset=utf-8' },
    });
  }
  return new Response(JSON.stringify(theme, null, 2) + '\n', {
    headers: {
      'content-type': 'application/json; charset=utf-8',
      'cache-control': 'public, max-age=300',
    },
  });
}
