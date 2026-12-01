import assert from 'node:assert/strict';
import test from 'node:test';
import { credentialProviders } from './api.ts';
import { createAIRuntimeAPI, outcomes } from './airuntime-api.ts';
import { modelProviders } from './catalog-api.ts';
import { serializeGmailMCPCredential } from './credentials.ts';
import {
  isPrimaryModel,
  isSecondaryModel,
  typeSafeModelID,
} from './model-catalog.ts';
import {
  blockedReasons,
  createMailProcessingAPI,
  processingErrorCodes,
} from './mail-processing-api.ts';
import { createMailAPI, probeErrors } from './mail-api.ts';

const profile_id = '01111111-1111-1111-1111-111111111111';

test('Gmail MCP credentials include the Standard declaration and bounded project limit', () => {
  const fields = {
    ClientID: 'synthetic.apps.googleusercontent.com',
    ClientSecret: 'synthetic-secret',
    RedirectURI: 'https://example.invalid/v1/mail/oauth/callback/gmail',
    ProjectID: 'synthetic-project',
    Standard: true,
    DailyLimit: 4500,
  };
  assert.deepEqual(JSON.parse(serializeGmailMCPCredential(fields)), fields);
  assert.throws(() =>
    serializeGmailMCPCredential({ ...fields, Standard: false }),
  );
  assert.throws(() =>
    serializeGmailMCPCredential({ ...fields, DailyLimit: 5001 }),
  );
  assert.ok(credentialProviders.includes('gmail_mcp_oauth'));
  assert.ok(credentialProviders.includes('typesafe'));
});

test('only the pinned TypeSafe model is selectable as primary and none as secondary', () => {
  assert.ok(modelProviders.includes('typesafe'));
  const pinned = {
    provider: 'typesafe',
    model_id: typeSafeModelID,
    enabled: true,
    available: true,
  } as const;
  assert.equal(isPrimaryModel(pinned), true);
  assert.equal(isPrimaryModel({ ...pinned, model_id: 'jev' }), false);
  assert.equal(isSecondaryModel(pinned), false);
  assert.equal(isSecondaryModel({ ...pinned, provider: 'openrouter' }), true);
  assert.ok(outcomes.includes('typesafe_insufficient_balance'));
  assert.ok(blockedReasons.includes('gmail_ai_eligibility_required'));
  assert.ok(processingErrorCodes.includes('gmail_ai_eligibility_required'));
  assert.ok(probeErrors.includes('gmail_mcp_quota_exceeded'));
});

test('eligibility API projects a revocation to its four guard values and rejects incomplete approvals', async () => {
  const calls: Array<{ method: string | undefined; body: unknown }> = [];
  const saved = {
    profile_id,
    policy_version: 4,
    version: 2,
    route_compatible: true,
    enabled: false,
    eligible: false,
    organization_id: '',
    primary_evidence: '',
    secondary_evidence: '',
    terms_version: '2026-12-01',
    confirmed_at: null,
    expires_at: null,
  };
  const api = createMailProcessingAPI(
    'https://example.invalid',
    async (url, init) => {
      assert.equal(
        url,
        'https://example.invalid/v1/admin/mail-processing/gmail-eligibility',
      );
      calls.push({
        method: init?.method,
        body: init?.body ? JSON.parse(String(init.body)) : undefined,
      });
      return Response.json(saved);
    },
  );
  const token = async () => 'synthetic';
  assert.deepEqual(await api.gmailEligibility(token), saved);
  await api.saveGmailEligibility(
    { profile_id, policy_version: 4, expected_version: 1, enabled: false },
    token,
  );
  await assert.rejects(() =>
    api.saveGmailEligibility(
      {
        profile_id,
        policy_version: 4,
        expected_version: 2,
        enabled: true,
        organization_id: 'organization-987',
        primary_evidence: 'evidence/123',
        secondary_evidence: 'evidence/456',
        primary_confirmed: true,
        secondary_confirmed: false,
        expires_at: '2999-01-01T00:00:00Z',
      },
      token,
    ),
  );
  assert.deepEqual(calls, [
    { method: 'GET', body: undefined },
    {
      method: 'PUT',
      body: {
        profile_id,
        policy_version: 4,
        expected_version: 1,
        enabled: false,
      },
    },
  ]);
});

test('synthetic runtime requests only include the TypeSafe cost field with explicit approval', async () => {
  const sent: Record<string, unknown>[] = [];
  const api = createAIRuntimeAPI(
    'https://example.invalid',
    async (_url, init) => {
      sent.push(JSON.parse(String(init?.body)));
      return new Response(null, { status: 503 });
    },
  );
  const token = async () => 'synthetic';
  const request = { expected_version: 1, profile_id, request_id: profile_id };
  await assert.rejects(() => api.requestTest(request, token));
  await assert.rejects(() =>
    api.requestTest({ ...request, confirm_typesafe_test_cost: true }, token),
  );
  assert.deepEqual(sent, [
    request,
    { ...request, confirm_typesafe_test_cost: true },
  ]);
});

test('the owner can read Gmail retention counts and malformed counts are rejected', async () => {
  const snapshot = {
    records: { billing_events: 2 },
    mixed_source_contracts: 1,
    unresolved: ['contract_field_provenance'],
  };
  let data: unknown = snapshot;
  const api = createMailAPI('https://example.invalid', async (url, init) => {
    assert.equal(
      url,
      `https://example.invalid/v1/mail/accounts/${profile_id}/gmail-retention-inventory`,
    );
    assert.equal(init?.method, 'GET');
    return Response.json(data);
  });
  const token = async () => 'synthetic';
  assert.deepEqual(
    await api.gmailRetentionInventory(profile_id, token),
    snapshot,
  );
  data = { ...snapshot, records: { billing_events: -2 } };
  await assert.rejects(() => api.gmailRetentionInventory(profile_id, token));
});
