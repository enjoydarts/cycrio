<script lang="ts">
  import { onMount } from 'svelte';
  import { ApiError, type TokenProvider } from './api.ts';
  import type { APIToken, APITokensAPI } from './api-tokens-api.ts';
  import ActionGroup from './ActionGroup.svelte';
  import Button from './Button.svelte';
  import DataTable from './DataTable.svelte';
  import LibraryHeader from './LibraryHeader.svelte';
  import LibraryPanel from './LibraryPanel.svelte';
  import Modal from './Modal.svelte';

  let {
    api,
    token,
    onDenied,
  }: {
    api: APITokensAPI;
    token: TokenProvider;
    onDenied: () => void;
  } = $props();
  const lifetime = new AbortController();
  const { signal } = lifetime;
  const dateTime = new Intl.DateTimeFormat('ja-JP', {
    dateStyle: 'medium',
    timeStyle: 'short',
    timeZone: 'Asia/Tokyo',
  });

  let tokens = $state.raw<APIToken[]>([]);
  let loading = $state(true);
  let listError = $state('');
  let uncertain = $state<'発行' | '失効' | null>(null);
  let notice = $state('');
  let dialog = $state.raw<'create' | APIToken | null>(null);
  let name = $state('');
  let busy = $state(false);
  let formError = $state('');
  let secret = $state('');
  let copied = $state<'success' | 'failed' | null>(null);
  const blocked = $derived(loading || !!listError || !!uncertain || busy);

  onMount(() => {
    void reload();
    return () => {
      lifetime.abort();
      secret = '';
    };
  });

  function authDenied(error: unknown) {
    if (
      !(error instanceof ApiError) ||
      !['authentication_required', 'access_denied'].includes(error.code)
    )
      return false;
    onDenied();
    return true;
  }

  async function reload() {
    loading = true;
    listError = '';
    try {
      const entries = await api.list(token, signal);
      if (signal.aborted) return;
      tokens = entries;
      if (uncertain === '発行')
        notice =
          '一覧を再取得しました。値を取得できなかったトークンがあれば、失効してから新しいトークンを発行してください。';
      else if (uncertain === '失効')
        notice =
          '一覧を再取得しました。対象のトークンが残っている場合は、失効操作をやり直せます。';
      uncertain = null;
    } catch (error) {
      if (signal.aborted) return;
      listError = authDenied(error)
        ? 'ログイン状態を確認しています。'
        : 'トークンの一覧を取得できませんでした。';
    } finally {
      if (!signal.aborted) loading = false;
    }
  }

  function closeDialog() {
    dialog = null;
    name = '';
    secret = '';
    copied = null;
    formError = '';
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (blocked || !dialog || secret) return;
    const target = dialog;
    const action = target === 'create' ? '発行' : '失効';
    busy = true;
    formError = '';
    notice = '';
    try {
      if (target === 'create') {
        const issued = await api.create(name, token, signal);
        if (signal.aborted) return;
        tokens = [
          issued.token,
          ...tokens.filter(({ id }) => id !== issued.token.id),
        ];
        secret = issued.secret;
      } else {
        await api.revoke(target.id, token, signal);
        if (signal.aborted) return;
        tokens = tokens.filter(({ id }) => id !== target.id);
        closeDialog();
        notice = 'トークンを失効しました。';
      }
    } catch (error) {
      if (signal.aborted) return;
      if (authDenied(error)) formError = 'ログイン状態を確認しています。';
      else if (error instanceof ApiError && error.code === 'invalid_request')
        formError =
          target === 'create'
            ? 'トークン名を確認してください。'
            : '対象のトークンを確認できません。';
      else if (error instanceof ApiError && error.code === 'conflict')
        formError = `トークンを${action}できませんでした。時間をおいてから操作してください。`;
      else {
        closeDialog();
        uncertain = action;
      }
    } finally {
      if (!signal.aborted) busy = false;
    }
  }

  function focusSecret(field: HTMLInputElement) {
    field.focus();
  }

  async function copySecret(
    event: MouseEvent & { currentTarget: HTMLButtonElement },
  ) {
    const button = event.currentTarget;
    try {
      await navigator.clipboard.writeText(secret);
      if (button.isConnected) copied = 'success';
    } catch {
      if (button.isConnected) copied = 'failed';
    }
  }
</script>

<section class="library-page" aria-label="API トークン設定">
  <LibraryHeader
    title="API トークン"
    description="外部ツールから、自分の今後の請求予定を取得できます。"
  >
    {#snippet action()}
      <Button
        type="button"
        variant="primary"
        disabled={blocked}
        onclick={() => (dialog = 'create')}>トークンを発行</Button
      >
    {/snippet}
  </LibraryHeader>
  <LibraryPanel>
    <div class="library-content">
      <p><code>GET /v1/external/subscriptions/upcoming?days=30</code></p>
      <p>
        リクエストの <code>Authorization: Bearer</code> ヘッダーにトークンを指定します。
      </p>
      {#if uncertain}
        <p role="alert">
          トークンの{uncertain}結果を確認できません。一覧を再取得して、{uncertain}されたか確認してください。
        </p>
      {/if}
      {#if listError}<p role="alert">{listError}</p>{/if}
      {#if (uncertain || listError) && !loading}
        <Button type="button" onclick={reload}>一覧を再取得</Button>
      {/if}
      {#if loading}<p role="status">トークンを読み込んでいます。</p>{/if}
      {#if notice}<p role="status">{notice}</p>{/if}
      {#if !loading && !tokens.length && !listError && !uncertain}
        <p>有効なトークンはありません。</p>
      {/if}
    </div>
    {#if tokens.length}
      <DataTable responsive="cards" aria-label="有効な API トークン">
        <thead>
          <tr
            ><th scope="col">トークン名</th><th scope="col"
              >発行日時（日本時間）</th
            ><th scope="col" data-actions>操作</th></tr
          >
        </thead>
        <tbody>
          {#each tokens as item (item.id)}
            <tr>
              <td data-primary data-label="トークン名">{item.name}</td>
              <td data-label="発行日時（日本時間）"
                ><time datetime={item.created_at}
                  >{dateTime.format(new Date(item.created_at))}</time
                ></td
              >
              <td data-actions
                ><ActionGroup
                  ><Button
                    type="button"
                    wrap
                    disabled={blocked}
                    aria-label={`${item.name}を失効する`}
                    onclick={() => (dialog = item)}>失効する</Button
                  ></ActionGroup
                ></td
              >
            </tr>
          {/each}
        </tbody>
      </DataTable>
    {/if}
  </LibraryPanel>

  <Modal
    open={dialog !== null}
    title={secret
      ? '発行したトークン'
      : dialog === 'create'
        ? 'API トークンを発行'
        : 'API トークンを失効'}
    size="compact"
    {busy}
    onclose={closeDialog}
  >
    {#if secret}
      <p>
        トークンの値はこの画面で一度だけ表示されます。閉じる前にコピーして、安全な場所に保存してください。
      </p>
      <label class="field"
        >トークンの値
        <input
          type="text"
          readonly
          value={secret}
          autocomplete="off"
          spellcheck="false"
          {@attach focusSecret}
        />
      </label>
      <ActionGroup>
        <Button type="button" variant="primary" onclick={copySecret}
          >コピー</Button
        >
        <Button type="button" onclick={closeDialog}>完了</Button>
      </ActionGroup>
      {#if copied === 'success'}<p role="status">コピーしました。</p>{/if}
      {#if copied === 'failed'}<p role="alert">
          コピーできませんでした。トークンの値を選択してコピーしてください。
        </p>{/if}
    {:else if dialog}
      <form onsubmit={submit}>
        {#if dialog === 'create'}
          <label class="field"
            >トークン名（1〜100文字）
            <input
              type="text"
              bind:value={name}
              autocomplete="off"
              disabled={busy}
              required
            />
          </label>
        {:else}
          <p>
            「{dialog.name}」を失効すると、このトークンを使った外部ツールからのリクエストは拒否されます。
          </p>
        {/if}
        {#if formError}<p role="alert">{formError}</p>{/if}
        <ActionGroup>
          <Button
            type="submit"
            variant={dialog === 'create' ? 'primary' : 'danger'}
            wrap
            disabled={busy || (dialog === 'create' && !name.trim())}
          >
            {dialog === 'create' ? '発行する' : '失効する'}
          </Button>
          <Button type="button" disabled={busy} onclick={closeDialog}
            >キャンセル</Button
          >
        </ActionGroup>
      </form>
    {/if}
  </Modal>
</section>

<style>
  p {
    margin: 0 0 12px;
    overflow-wrap: anywhere;
  }
  .library-content p:last-child {
    margin-bottom: 0;
  }
  .field {
    display: grid;
    gap: 6px;
    margin: 0 0 16px;
  }
  .field input {
    width: 100%;
    padding: 8px 12px;
    color: var(--color-text);
    border: 1px solid var(--color-border);
    border-radius: 6px;
    background: var(--color-surface);
  }
  .field input[readonly] {
    font-family: ui-monospace, monospace;
  }
</style>
