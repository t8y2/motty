import { startOAuth, type ContributorAuthEnv } from '../../../../lib/contributorAuth';

type Context = { request: Request; env: ContributorAuthEnv };

export function onRequest({ request, env }: Context): Promise<Response> {
  return startOAuth(request, env);
}
