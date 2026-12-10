import { logout } from '../../../lib/contributorAuth';

export function onRequest(): Response {
  return logout();
}
