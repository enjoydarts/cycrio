<script lang="ts">
  import { page } from '$app/state';
  import { getAppSession } from '#lib/app-context.ts';
  import { settingsAccess, settingsSections } from '#lib/settings.ts';
  import MailAccounts from '#lib/MailAccounts.svelte';
  import Appearance from '#lib/Appearance.svelte';
  import AccountSettings from '#lib/AccountSettings.svelte';
  import APITokenSettings from '#lib/APITokenSettings.svelte';
  import NotificationSettings from '#lib/NotificationSettings.svelte';
  import { createErasureAPI } from '#lib/erasure-api.ts';
  import { createAPITokensAPI } from '#lib/api-tokens-api.ts';
  import AdminCredentials from '#lib/AdminCredentials.svelte';
  import ModelCatalog from '#lib/ModelCatalog.svelte';
  import AIUsage from '#lib/AIUsage.svelte';
  import AISetup from '#lib/AISetup.svelte';
  import IntegrationSettings from '#lib/IntegrationSettings.svelte';
  import { createIntegrationAPI } from '#lib/integrations-api.ts';
  import { PUBLIC_API_BASE_URL } from '$app/env/public';
  const integrationAPI = createIntegrationAPI(PUBLIC_API_BASE_URL);
  const erasureAPI = createErasureAPI(PUBLIC_API_BASE_URL);
  const apiTokensAPI = createAPITokensAPI(PUBLIC_API_BASE_URL);
  const session = getAppSession();
  const section = $derived(page.params.section ?? '');
  const access = $derived(
    session.user ? settingsAccess(section, session.user.role) : 'denied',
  );
  const title = $derived(
    access === 'allowed'
      ? (settingsSections.find((item) => item.id === section)?.title ?? '設定')
      : '設定',
  );
</script>

<svelte:head
  ><title>{title} — Cycrio</title><meta
    name="robots"
    content="noindex"
  /></svelte:head
>
<nav class="settings-breadcrumb" aria-label="設定の現在位置">
  <a class="settings-back" href="/settings">← 設定一覧に戻る</a>
  <span aria-hidden="true">/</span><span>{title}</span>
</nav>
<div class="settings-content">
  {#if access === 'denied'}
    <h1>管理者の権限が必要です</h1>
    <p>この設定を利用する権限がありません。</p>
    <a href="/settings/mail">メール連携へ戻る</a>
  {:else if access === 'not_found'}
    <h1>設定が見つかりません</h1>
    <p>指定された設定ページはありません。</p>
    <a href="/settings/mail">メール連携へ戻る</a>
  {:else}
    {#key section}
      {#if section === 'mail'}
        <MailAccounts
          api={session.mailAPI}
          syncAPI={session.mailSyncAPI}
          token={session.token}
          onDenied={session.onDenied}
          returnTo={page.url.searchParams.get('return_to')}
          oauthResult={page.url.searchParams.get('oauth')}
        />
      {:else if section === 'appearance'}
        <Appearance />
      {:else if section === 'notifications'}
        <NotificationSettings
          api={session.notificationsAPI}
          token={session.token}
          onDenied={session.onDenied}
          pushController={session.pushController}
        />
      {:else if section === 'account'}
        <AccountSettings
          api={erasureAPI}
          token={session.token}
          signOut={session.signOut}
        />
      {:else if section === 'api-tokens'}
        {#key session.scope}
          <APITokenSettings
            api={apiTokensAPI}
            token={session.token}
            onDenied={session.onDenied}
          />
        {/key}
      {:else if section === 'credentials'}
        <AdminCredentials
          apiBase={PUBLIC_API_BASE_URL}
          api={session.api}
          token={session.token}
          onDenied={session.onDenied}
        />
      {:else if section === 'integrations'}
        <IntegrationSettings
          api={integrationAPI}
          token={session.token}
          onDenied={session.onDenied}
        />
      {:else if section === 'catalog'}
        <ModelCatalog
          api={session.catalogAPI}
          apiBase={PUBLIC_API_BASE_URL}
          token={session.token}
          onDenied={session.onDenied}
        />
      {:else if ['ai', 'ai-models', 'ai-runtime', 'mail-policy'].includes(section)}
        <AISetup
          initialStage={section === 'ai-models'
            ? 'models'
            : section === 'ai-runtime'
              ? 'test'
              : section === 'mail-policy'
                ? 'permission'
                : undefined}
        />
      {:else if section === 'usage'}
        <AIUsage
          api={session.runtimeAPI}
          token={session.token}
          onDenied={session.onDenied}
        />
      {/if}
    {/key}
  {/if}
</div>

<style>
  .settings-breadcrumb {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.75rem;
    margin-bottom: 1.75rem;
    font-size: 0.8rem;
    color: var(--color-muted);
  }
  .settings-back {
    display: inline-flex;
    align-items: center;
    min-height: 44px;
    text-decoration: none;
  }
  .settings-content {
    min-width: 0;
    max-width: 1280px;
    margin-inline: auto;
  }
  @media (max-width: 700px) {
    .settings-back {
      display: block;
      width: fit-content;
      min-height: 44px;
      padding-block: 8px;
    }
  }
</style>
