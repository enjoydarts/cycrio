<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import { ApiError, type TokenProvider } from './api.ts';
  import type {
    GmailEligibility,
    GmailEligibilityInput,
    MailProcessingAPI,
    ProcessingPolicy,
  } from './mail-processing-api.ts';
  import { datetime } from './model-catalog.ts';
  import Button from './Button.svelte';
  import ActionGroup from './ActionGroup.svelte';

  let {
    api,
    token,
    onDenied,
    policy,
    profileID,
    onDirty,
  }: {
    api: MailProcessingAPI;
    token: TokenProvider;
    onDenied: () => void;
    policy: ProcessingPolicy | null;
    profileID: string;
    onDirty: (dirty: boolean) => void;
  } = $props();

  let status = $state.raw<GmailEligibility | null>(null);
  let busy = $state(true);
  let dirty = $state(false);
  let error = $state('');
  let success = $state('');
  let primary = $state(false);
  let secondary = $state(false);
  let request: AbortController | undefined;
  let form = $state<HTMLFormElement>();
  const stale = $derived(
    !!status &&
      (status.profile_id !== profileID ||
        status.policy_version !== (policy?.version ?? 0)),
  );
  const canApprove = $derived(
    !!status?.route_compatible && !!policy?.enabled && !stale,
  );

  function edit() {
    dirty = true;
    success = '';
    onDirty(true);
  }
  function clearForm() {
    form?.reset();
    primary = false;
    secondary = false;
    dirty = false;
    onDirty(false);
  }
  function begin() {
    request?.abort();
    request = new AbortController();
    error = '';
    success = '';
    busy = true;
    return request.signal;
  }
  function fail(cause: unknown) {
    if (cause instanceof ApiError) {
      if (
        cause.code === 'access_denied' ||
        cause.code === 'authentication_required'
      ) {
        onDenied();
        return;
      }
      if (cause.code === 'conflict') {
        error =
          '実行設定または送信許可が変更されました。状態を更新してから条件を確認してください。';
        return;
      }
      if (cause.code === 'invalid_request') {
        error = '組織 ID、確認根拠の参照番号、有効期限を確認してください。';
        return;
      }
    }
    error = 'Gmail の適格性を確認できませんでした。状態を更新してください。';
  }
  async function reload() {
    const signal = begin();
    try {
      const latest = await api.gmailEligibility(token, signal);
      if (signal.aborted) return;
      status = latest;
      clearForm();
    } catch (cause) {
      if (!signal.aborted) fail(cause);
    } finally {
      if (!signal.aborted) busy = false;
    }
  }
  async function save(values: GmailEligibilityInput) {
    const signal = begin();
    try {
      const latest = await api.saveGmailEligibility(values, token, signal);
      if (signal.aborted) return;
      status = latest;
      clearForm();
      success = values.enabled
        ? 'Gmail の送信先の適格性を保存しました。'
        : 'Gmail の適格性確認を取り消しました。';
    } catch (cause) {
      if (!signal.aborted) fail(cause);
    } finally {
      if (!signal.aborted) busy = false;
    }
  }
  function basis() {
    return (
      status && {
        profile_id: status.profile_id,
        policy_version: status.policy_version,
        expected_version: status.version,
      }
    );
  }
  function submit(event: SubmitEvent) {
    event.preventDefault();
    const current = basis();
    if (!current || busy || !canApprove || !primary || !secondary) return;
    const fields = new FormData(event.currentTarget as HTMLFormElement);
    const read = (name: string) => String(fields.get(name) ?? '').trim();
    const expiry = new Date(`${read('expires_at')}:00+09:00`);
    if (!Number.isFinite(expiry.getTime()) || expiry.getTime() <= Date.now()) {
      error = '日本時間で未来の有効期限を指定してください。';
      return;
    }
    void save({
      ...current,
      enabled: true,
      organization_id: read('organization_id'),
      primary_evidence: read('primary_evidence'),
      secondary_evidence: read('secondary_evidence'),
      primary_confirmed: primary,
      secondary_confirmed: secondary,
      expires_at: expiry.toISOString(),
    });
  }
  function revoke() {
    const current = basis();
    if (current && status?.enabled && !busy && !stale)
      void save({ ...current, enabled: false });
  }
  $effect(() => {
    // Reload when the active profile or ordinary mail policy changes.
    if (profileID || policy?.version !== undefined) {
      untrack(() => {
        if (!dirty) void reload();
      });
    }
  });
  onDestroy(() => {
    request?.abort();
    if (dirty) onDirty(false);
  });
</script>

<section
  class="gmail-eligibility"
  aria-labelledby="gmail-eligibility-title"
  aria-busy={busy && !!profileID}
>
  <h3 id="gmail-eligibility-title">Gmail 由来データの送信先の適格性</h3>
  <p>
    Gmail の取り込み・解析を開始する前に、TypeSafe と OpenRouter
    に本文を送れる条件を確認して記録します。メール連携の接続確認とラベル選択は先に進められます。
  </p>
  {#if error}<p role="alert" class="setup-feedback error">{error}</p>{/if}
  {#if success}<p role="status" class="setup-feedback">{success}</p>{/if}
  {#if !profileID}<p>先に AI の実行設定を有効化してください。</p>
  {:else if stale}<p role="status">
      実行設定または送信許可が変更されました。状態を更新すると編集中の確認内容を破棄します。
    </p>
  {:else if status}
    <p>
      <strong
        >{status.eligible
          ? '確認済み'
          : status.enabled
            ? '再確認が必要'
            : '未確認'}</strong
      >
    </p>
    {#if !status.route_compatible}<p>
        「1 モデル・料金」で一次を Jev 1.14、二次を OpenRouter の確認済み ZDR
        配信先に設定し、「2 接続確認」で有効化してください。
      </p>
    {:else if !policy?.enabled}<p>
        上のメール本文の送信許可を先に保存してください。
      </p>{/if}
    {#if status.confirmed_at}<p>
        確認日時（日本時間） {datetime(status.confirmed_at)} ・ 確認条件の版 {status.terms_version}
      </p>{/if}
    {#if status.expires_at}<p>
        有効期限（日本時間） {datetime(status.expires_at)}
      </p>{/if}
  {:else if busy}<p role="status">Gmail の適格性を確認しています…</p>{/if}
  {#if canApprove}
    <form bind:this={form} onsubmit={submit} oninput={edit}>
      <div class="setup-grid">
        <label
          >TypeSafe の組織 ID<input
            name="organization_id"
            maxlength="128"
            value={status?.organization_id ?? ''}
            required
            disabled={busy}
            spellcheck="false"
          /><small>TypeSafe の Settings → Organization に表示される ID</small
          ></label
        >
        <label
          >確認の有効期限（日本時間）<input
            type="datetime-local"
            name="expires_at"
            required
            disabled={busy}
          /><small>確認した条件を見直す日と時刻</small></label
        >
        <label
          >TypeSafe の確認根拠 ID<input
            name="primary_evidence"
            maxlength="128"
            value={status?.primary_evidence ?? ''}
            required
            disabled={busy}
            spellcheck="false"
          /><small
            >組織の ZDR 適用と保持条件を確認したチケット番号や記録の ID</small
          ></label
        >
        <label
          >OpenRouter の確認根拠 ID<input
            name="secondary_evidence"
            maxlength="128"
            value={status?.secondary_evidence ?? ''}
            required
            disabled={busy}
            spellcheck="false"
          /><small
            >選んだ配信先の ZDR と保持条件を確認したチケット番号や記録の ID</small
          ></label
        >
      </div>
      <label class="check"
        ><input
          type="checkbox"
          bind:checked={primary}
          disabled={busy}
          required
        />TypeSafe の組織で ZDR が有効で、保持・削除とテレメトリーの扱いが Gmail
        由来データの条件を満たすことを確認しました</label
      >
      <label class="check"
        ><input
          type="checkbox"
          bind:checked={secondary}
          disabled={busy}
          required
        />OpenRouter の固定配信先で ZDR
        とデータ収集拒否が適用され、保持・削除とデータ利用の条件を確認しました</label
      >
      <ActionGroup spacing="before">
        <Button
          type="submit"
          variant="primary"
          wrap
          disabled={busy || !primary || !secondary}>Gmail の適格性を保存</Button
        >
      </ActionGroup>
    </form>
  {/if}
  {#if profileID}
    <ActionGroup spacing="before">
      <Button type="button" wrap disabled={busy} onclick={reload}
        >{dirty ? '入力を破棄して状態を更新' : '適格性の状態を更新'}</Button
      >
      {#if status?.enabled}
        <Button type="button" wrap disabled={busy || stale} onclick={revoke}
          >Gmail の適格性確認を取り消す</Button
        >
      {/if}
    </ActionGroup>
  {/if}
</section>

<style>
  .gmail-eligibility {
    display: grid;
    gap: var(--space-3, 0.75rem);
    margin-block-start: var(--space-6, 1.5rem);
  }
  form {
    display: grid;
    gap: var(--space-3, 0.75rem);
  }
</style>
