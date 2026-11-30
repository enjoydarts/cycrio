import { account } from '../src/lib/mail-test-fixtures.ts';
import type { MailAccount } from '../src/lib/mail-api.ts';
import { changeEvidence } from '../src/lib/subscription-changes-fixtures.ts';
import { processingPreview } from '../src/lib/mail-processing-fixtures.ts';

export function mailFranklyFixture() {
  let current: MailAccount | null = null;
  let removed: MailAccount | null = null;
  const path = '/synthetic/v1/mail/accounts';
  return (url: URL, method: string, body: Record<string, unknown> | null) => {
    if (
      method === 'GET' &&
      url.pathname === '/synthetic/v1/mail/oauth/providers'
    )
      return Response.json({
        providers: [
          { provider: 'gmail', ready: false },
          { provider: 'outlook', ready: false },
        ],
      });
    if (method === 'GET' && url.pathname === path)
      return Response.json({ accounts: current ? [current] : [] });
    if (method === 'GET' && url.pathname === path + '/history') {
      const history = () =>
        Response.json({ accounts: [current, removed].filter(Boolean) });
      if (!window.browserTest.deferMailHistory) return history();
      return new Promise<Response>((resolve) => {
        window.browserTest.releaseMailHistory = () => {
          window.browserTest.deferMailHistory = false;
          resolve(history());
        };
      });
    }
    if (
      method === 'GET' &&
      current &&
      url.pathname === `${path}/${current.id}/processing-preview`
    )
      return Response.json(processingPreview({ account_id: current.id }));
    if (
      method === 'POST' &&
      url.pathname ===
        `${path}/${(current ?? removed)?.id}/processing-reanalyze`
    )
      return new Response(null, { status: removed ? 404 : 503 });
    if (
      method === 'GET' &&
      url.pathname === '/synthetic/v1/subscriptions/candidates'
    ) {
      const filter = url.searchParams.get('account_id');
      const candidates =
        removed && (!filter || filter === removed.id)
          ? [
              {
                result_id: removed.id,
                event_index: 0,
                account_id: removed.id,
                account_label: removed.label,
                event: {
                  ...changeEvidence().original_event,
                  service: '履歴に残った合成サービス',
                },
                mail_count: 1,
              },
            ]
          : [];
      return Response.json({
        candidates,
        total: candidates.length,
        limit: 20,
        offset: 0,
      });
    }
    const historyAccount = removed ?? current;
    if (
      method === 'GET' &&
      historyAccount &&
      url.pathname === `${path}/${historyAccount.id}/import-history`
    )
      return Response.json({
        last_sync_started_at: '2026-10-25T00:00:00Z',
        last_analysis_started_at: '2026-10-25T00:01:00Z',
        automation_activity: {
          state: 'enabled',
          next_check_at: '2026-10-25T00:05:00Z',
          retry_at: null,
          busy: false,
        },
        history: [
          {
            id: `manual:${historyAccount.id}`,
            kind: 'manual',
            created_at: '2026-10-25T00:00:00Z',
            since: null,
            before: null,
            state: 'failed',
            is_current: false,
            incremental: false,
            discovered_count: 2,
            pending_count: 0,
            completed_count: 1,
            candidate_count: 1,
            registered_count: 1,
            failed_count: 1,
            unknown_count: 0,
            active_run_id: null,
          },
        ],
        total: 1,
        limit: 20,
        offset: 0,
      });
    if (
      method === 'POST' &&
      current &&
      url.pathname === `${path}/${current.id}/disconnect`
    ) {
      if (body?.expected_version !== current.version)
        throw Error('Unexpected synthetic disconnect version');
      current = {
        ...current,
        version: current.version + 1,
        state: 'disconnected',
      };
      return Response.json(current);
    }
    if (
      method === 'DELETE' &&
      current &&
      url.pathname === `${path}/${current.id}`
    ) {
      if (
        current.state !== 'disconnected' ||
        body?.expected_version !== current.version ||
        body.confirmed !== true
      )
        throw Error('Unexpected synthetic removal confirmation');
      removed = {
        ...current,
        version: current.version + 1,
        removed_at: '2026-10-26T00:00:00Z',
      };
      current = null;
      return new Response(null, { status: 503 });
    }
    if (
      method === 'DELETE' &&
      removed &&
      url.pathname === `${path}/${removed.id}` &&
      body?.expected_version === removed.version - 1 &&
      body.confirmed === true
    ) {
      return Response.json({ id: removed.id });
    }
    if (method === 'PUT' && url.pathname.startsWith(path + '/')) {
      if (
        JSON.stringify(Object.keys(body ?? {}).sort()) !==
          JSON.stringify(
            [
              'expected_version',
              'label',
              'login',
              'app_password',
              'provider',
            ].sort(),
          ) ||
        body?.provider !== 'franklymail' ||
        body.expected_version !== (current?.version ?? 0) ||
        body.label !== '合成FranklyMail' ||
        body.login !== 'synthetic@example.com' ||
        body.app_password !== 'synthetic-app-password'
      )
        throw Error('Unexpected synthetic JMAP credential request');
      current = account({
        id: url.pathname.slice(path.length + 1),
        provider: 'franklymail',
        label: String(body.label),
        version: (current?.version ?? 0) + 1,
      });
      return Response.json(current);
    }
    throw Error('Unexpected synthetic JMAP request');
  };
}
