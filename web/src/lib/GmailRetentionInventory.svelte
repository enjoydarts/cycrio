<script lang="ts">
  import { onDestroy } from 'svelte';
  import { ApiError, type TokenProvider } from './api.ts';
  import type { GmailRetentionInventory } from './mail-api.ts';
  import Button from './Button.svelte';
  import ActionGroup from './ActionGroup.svelte';
  import DataTable from './DataTable.svelte';
  let {
    accountID,
    read,
    token,
    onDenied,
  }: {
    accountID: string;
    read: (
      id: string,
      token: TokenProvider,
      signal?: AbortSignal,
    ) => Promise<GmailRetentionInventory>;
    token: TokenProvider;
    onDenied: () => void;
  } = $props();
  let snapshot = $state.raw<GmailRetentionInventory | null>(null);
  let busy = $state(false);
  let failed = $state(false);
  let request: AbortController | undefined;
  const labels: Record<string, string> = {
    credential_versions: '資格情報の版',
    folders: 'フォルダー設定',
    probes: '接続確認',
    account_audit: 'メール接続の監査',
    discovered_messages: '取得済みのメール参照',
    message_memberships: 'メールとフォルダーの対応',
    sync_runs: '同期履歴',
    sync_run_folders: '同期履歴のフォルダー',
    sync_cursors: '同期位置',
    sync_audit: '同期の監査',
    automation_configs: '自動取り込みの設定',
    automation_progress: '自動取り込みの進捗',
    processing_runs: '解析履歴',
    processing_results: '解析結果',
    processing_retry_batches: '解析の再試行',
    processing_audit: '解析の監査',
    candidate_dismissals: '候補の除外',
    candidate_automation_results: '自動登録の結果',
    candidate_automation_events: '自動登録のイベント',
    contracts: 'Gmail を出典に含む契約',
    contract_sources: '契約の出典参照',
    contract_change_receipts: '契約変更の履歴',
    scheduled_changes: '予約済みの契約変更',
    scheduled_sources: '予約済み変更の出典参照',
    billing_events: '請求イベント',
    billing_event_sources: '請求イベントの出典参照',
    billing_source_detachments: '請求の出典分離',
    billing_automation_work: '請求の自動処理',
    billing_automation_events: '請求の自動処理イベント',
    ai_calls: 'AI の呼び出し',
    ai_usage_revisions: 'AI 使用量の版',
    notifications: '通知',
    notification_deliveries: '通知の配信履歴',
    notification_import_episodes: '取り込み通知の処理',
    notification_review_records: '確認待ち通知の記録',
  };
  const limitations: Record<string, string> = {
    contract_field_provenance: '契約項目ごとの出典',
    detached_or_source_free_billing_values:
      '出典を解除済み、または保持していない請求値',
    source_free_ai_calls: '出典参照のない AI 呼び出し',
    source_free_notifications: '出典参照のない通知',
    candidate_projections: '候補の派生表示',
    external_copies_and_operational_history:
      '外部の複製、バックアップ、運用履歴',
  };
  const records = $derived(
    Object.entries(snapshot?.records ?? {}).filter(
      ([key, count]) => count > 0 && Object.hasOwn(labels, key),
    ),
  );
  const unresolved = $derived(
    snapshot?.unresolved.filter((key) => Object.hasOwn(limitations, key)) ?? [],
  );
  async function load() {
    if (busy) return;
    const current = new AbortController();
    request = current;
    busy = true;
    failed = false;
    try {
      const data = await read(accountID, token, current.signal);
      if (!current.signal.aborted) snapshot = data;
    } catch (cause) {
      if (current.signal.aborted) return;
      if (
        cause instanceof ApiError &&
        (cause.code === 'authentication_required' ||
          cause.code === 'access_denied')
      )
        onDenied();
      else failed = true;
    } finally {
      if (!current.signal.aborted) busy = false;
    }
  }
  onDestroy(() => request?.abort());
</script>

<details class="mail-step">
  <summary>Gmail 由来の保存データを確認</summary>
  <p>
    この接続を出典として追跡できる件数を表示します。同じ記録が複数項目に含まれる場合があります。
  </p>
  <ActionGroup spacing="before">
    <Button type="button" wrap disabled={busy} onclick={load}
      >{snapshot ? '件数を更新' : '保存データの件数を確認'}</Button
    >
  </ActionGroup>
  {#if busy}<p role="status">件数を確認しています…</p>{/if}
  {#if failed}<p role="alert">保存データの件数を取得できませんでした。</p>{/if}
  {#if snapshot}
    <p>複数の出典を持つ契約 {snapshot.mixed_source_contracts} 件</p>
    {#if records.length}
      <DataTable aria-label="Gmail 由来の保存データ件数" responsive="compact">
        <thead
          ><tr><th scope="col">保存データ</th><th scope="col">件数</th></tr
          ></thead
        >
        <tbody
          >{#each records as [key, count] (key)}
            <tr
              ><th scope="row" data-label="保存データ" data-primary
                >{labels[key]}</th
              ><td data-label="件数">{count}</td></tr
            >
          {/each}</tbody
        >
      </DataTable>
    {:else}<p>出典を追跡できる保存データは 0 件です。</p>{/if}
    {#if unresolved.length}
      <p>次の情報は件数から確認できません。</p>
      <ul>
        {#each unresolved as key (key)}<li>{limitations[key]}</li>{/each}
      </ul>
    {/if}
  {/if}
</details>
