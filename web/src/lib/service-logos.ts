import { serviceLogoIndex } from './generated/service-logo-index.ts';
import { normalizeBrandName } from './service-logo-normalize.ts';
import {
  aliases,
  bareURL,
  domains,
  planSuffix,
  productPaths,
  schemeURL,
  specialNames,
  urlScheme,
} from './service-logo-rules.ts';
import { mailServiceForAccount } from './mail-service-presets.ts';

export type ServiceLogo = {
  slug: string;
  title: string;
  src: string;
  background?: 'dark';
};

function lookup(key: string): ServiceLogo | null {
  return Object.hasOwn(serviceLogoIndex, key) ? serviceLogoIndex[key] : null;
}
function brand(key: string): ServiceLogo | null {
  const slug = aliases.get(key);
  return (slug ? lookup(normalizeBrandName(slug)) : null) ?? lookup(key);
}

export function resolveServiceLogo(
  name: string | null | undefined,
): ServiceLogo | null {
  if (typeof name !== 'string' || !name.trim() || name.length > 512)
    return null;
  const value = name.trim();
  if (schemeURL.test(value) || bareURL.test(value)) {
    try {
      const url = new URL(value.includes('://') ? value : `https://${value}`);
      if (
        !['http:', 'https:'].includes(url.protocol) ||
        url.username ||
        url.password ||
        url.port
      )
        return null;
      const host = url.hostname.replace(/^www\./, '');
      const product = productPaths.find(
        ([hosts, pattern]) =>
          hosts.includes(host) && pattern.test(url.pathname),
      );
      if (product) return lookup(product[2]);
      if (Object.hasOwn(domains, host))
        return lookup(normalizeBrandName(domains[host]));
      // Some official brand titles are domains (Chess.com, Last.fm). Only
      // their exact hostname/title pair may supplement the explicit mapping.
      const namedDomain = lookup(normalizeBrandName(host));
      return namedDomain?.title.normalize('NFKC').toLowerCase() === host
        ? namedDomain
        : null;
    } catch {
      return null;
    }
  }
  const normalized = value.normalize('NFKC');
  for (const { pattern, slug, excludeSchemes } of specialNames) {
    if ((!excludeSchemes || !urlScheme.test(value)) && pattern.test(normalized))
      return lookup(slug);
  }
  const key = normalizeBrandName(normalized);
  const exact = brand(key);
  if (exact) return exact;
  for (let end = key.length - 1; end >= 3; end--) {
    if (!planSuffix.test(key.slice(end))) continue;
    const matched = brand(key.slice(0, end));
    if (matched) return matched;
  }
  return null;
}

const imapLogoHosts: Record<string, string> = {
  'mx.faivelo.com': 'faivelo',
  'mail.infomaniak.com': 'infomaniak',
  'mail.kagimail.com': 'kagimail',
  'mail.spacemail.com': 'spacemail',
};
const mxrouteImapHost =
  /^[a-z\d](?:[a-z\d-]{0,61}[a-z\d])?\.(?:mxrouting\.net|mxlogin\.com)$/;

export function resolveMailLogo(
  provider: string,
  host?: string,
): ServiceLogo | null {
  const slug: Record<string, string> = {
    gmail: 'gmail',
    google: 'gmail',
    google_workspace: 'gmail',
    gmail_workspace: 'gmail',
    outlook: 'outlook',
    microsoft: 'outlook',
    hotmail: 'outlook',
    fastmail: 'fastmail',
  };
  if (Object.hasOwn(slug, provider))
    return lookup(normalizeBrandName(slug[provider]));
  if (provider === 'imap') {
    const hostname = host?.trim().toLowerCase();
    if (hostname) {
      if (Object.hasOwn(imapLogoHosts, hostname))
        return lookup(imapLogoHosts[hostname]);
      if (mxrouteImapHost.test(hostname)) return lookup('mxroute');
    }
  }
  const service = mailServiceForAccount({ provider, host });
  return service.logoSlug ? lookup(normalizeBrandName(service.logoSlug)) : null;
}
