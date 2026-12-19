import { buildThemeIndex } from '@/lib/themes';

export const dynamic = 'force-static';

export function GET() {
  return new Response(JSON.stringify(buildThemeIndex(), null, 2) + '\n', {
    headers: {
      'content-type': 'application/json; charset=utf-8',
      'cache-control': 'public, max-age=300',
    },
  });
}
