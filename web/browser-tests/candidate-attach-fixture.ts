import type { Candidate } from '../src/lib/approval-api.ts';
import type { Subscription } from '../src/lib/subscriptions-api.ts';
import { changeEvidence } from '../src/lib/subscription-changes-fixtures.ts';

export function candidateAttachFixture(initial: Subscription) {
  const path = '/synthetic/v1/subscriptions';
  let subscription = initial;
  let pending: Candidate[] = [3, 2, 1].map((day) => ({
    result_id: `55555555-5555-4555-8555-55555555555${day}`,
    event_index: 0,
    account_id: initial.id,
    account_label: '合成接続',
    event: { ...changeEvidence().original_event, service: initial.service },
    received_at: `2026-12-0${day}T00:00:00Z`,
    mail_count: 1,
    related_count: 1,
  }));

  return (url: URL, method: string, body: Record<string, unknown> | null) => {
    const limit = Number(url.searchParams.get('limit') ?? 20);
    if (method === 'GET' && url.pathname === `${path}/candidates`) {
      const candidates = pending.slice(0, 1).map((row) => ({
        ...row,
        mail_count: pending.length,
        related_count: pending.length,
      }));
      return Response.json({
        candidates,
        total: candidates.length,
        limit,
        offset: 0,
      });
    }
    if (method === 'GET' && url.pathname === `${path}/candidates/related`)
      return Response.json({
        candidates: pending,
        total: pending.length,
        limit,
        offset: 0,
      });
    if (method === 'GET' && url.pathname === path)
      return Response.json({
        subscriptions: [subscription],
        total: 1,
        limit,
        offset: 0,
      });
    if (
      method === 'POST' &&
      url.pathname === `${path}/${initial.id}/sources` &&
      body
    ) {
      const refs = [
        {
          result_id: body.source_result_id,
          event_index: body.source_event_index,
        },
        ...(Array.isArray(body.additional_sources)
          ? body.additional_sources
          : []),
      ];
      const sources = pending.filter((row) =>
        refs.some(
          (ref) =>
            ref.result_id === row.result_id &&
            ref.event_index === row.event_index,
        ),
      );
      if (
        body.expected_version !== subscription.version ||
        body.confirmed !== true ||
        sources.length !== refs.length
      )
        throw Error('Unexpected candidate attachment');
      pending = pending.filter((row) => !sources.includes(row));
      subscription = {
        ...subscription,
        version: subscription.version + 1,
        sources: [
          ...subscription.sources,
          ...sources.map((row) => ({
            result_id: row.result_id,
            event_index: row.event_index,
            original_event: row.event,
          })),
        ],
      };
      return Response.json(subscription);
    }
    throw Error('Unexpected candidate review path');
  };
}
