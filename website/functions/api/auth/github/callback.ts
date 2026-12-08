import { finishOAuth, type ContributorAuthEnv } from '../../../../lib/contributorAuth';

type Context = { request: Request; env: ContributorAuthEnv };

export function onRequest({ request, env }: Context): Promise<Response> {
  return finishOAuth(request, env);
}
