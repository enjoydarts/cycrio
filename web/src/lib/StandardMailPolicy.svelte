<script lang="ts">
  import Button from './Button.svelte';
  import ActionGroup from './ActionGroup.svelte';
  import { onDestroy } from 'svelte';
  import type {
    PolicyState,
    PolicyInput,
    StandardPolicyInput,
  } from './mail-processing-api.ts';
  import { datetime } from './model-catalog.ts';
  import {
    createStandardReview,
    editStandardConsent,
    reconcileStandardReview,
    standardConsentInput,
    type StandardReview,
    type StandardConsent,
  } from './standard-policy-draft.ts';
  let {
    state: policyState,
    busy,
    reloadRequired = false,
    save,
    saveCustom,
    onDirty = () => {},
  }: {
    state: PolicyState | null;
    busy: boolean;
    reloadRequired?: boolean;
    save: (input: StandardPolicyInput) => Promise<boolean>;
    saveCustom: (input: PolicyInput) => Promise<boolean>;
    onDirty?: (dirty: boolean) => void;
  } = $props();
  let review = $state<StandardReview | null>(null),
    saved = $state(false),
    reviewing = $state(false);
  let disposed = false;
  onDestroy(() => {
    disposed = true;
    review = null;
  });
  const form = $derived(review?.draft ?? null),
    conflict = $derived(review?.conflict ?? false);
  const terms = $derived(policyState?.standard_terms),
    route = $derived(terms?.secondary_route);
  const customSecondary = $derived(form?.values.secondary_mode === 'custom');
  const proofCurrent = $derived(
    !!policyState?.policy?.standard_proof &&
      (policyState.policy.standard_proof.primary_mode !== 'standard' ||
        (policyState?.policy?.standard_proof?.primary_terms?.id ===
          terms?.primary.id &&
          policyState?.policy?.standard_proof?.primary_terms?.version ===
            terms?.primary.version)) &&
      (policyState.policy.standard_proof.secondary_mode !== 'standard' ||
        (policyState.policy.standard_proof.secondary_terms?.id ===
          terms?.secondary?.id &&
          policyState.policy.standard_proof.secondary_terms?.version ===
            terms?.secondary?.version)),
  );
  const alreadyPermitted = $derived(
    !!policyState?.policy?.enabled && proofCurrent,
  );
  function adopt() {
    const current = policyState;
    if (disposed || !current) return;
    review = createStandardReview(current);
    saved = false;
    onDirty(false);
  }
  $effect(() => {
    if (disposed || !policyState) return;
    const next = reconcileStandardReview(review, policyState);
    if (next !== review) review = next;
  });
  function edit(patch: Partial<StandardConsent>) {
    if (!form || !review || busy) return;
    review = {
      ...review,
      draft: {
        ...form,
        dirty: true,
        values: editStandardConsent(form.values, patch),
      },
    };
    saved = false;
    onDirty(true);
  }
  const input = $derived(
    review && policyState ? standardConsentInput(review, policyState) : null,
  );
  const valid = $derived(!reloadRequired && !!input);
  async function submit() {
    if (
      !valid ||
      !form ||
      !policyState?.profile ||
      busy ||
      reloadRequired ||
      disposed
    )
      return;
    const ok = await save(input!);
    if (ok && !disposed && policyState) {
      adopt();
      saved = true;
    }
  }
  async function stop() {
    const policy = policyState?.policy;
    if (!policy || busy || disposed) return;
    const ok = await saveCustom({
      expected_version: policy.version,
      profile_id: policy.profile_id,
      enabled: false,
      full_email_allowed: policy.full_email_allowed ?? false,
      primary_retention: policy.primary_retention,
      secondary_retention: policy.secondary_retention,
      primary_confirmed: policy.primary_confirmed,
      secondary_confirmed: policy.secondary_confirmed,
    });
    if (ok && !disposed && policyState) adopt();
  }
</script>

{#if policyState}<section aria-labelledby="standard-permission-heading">
    <h2 id="standard-permission-heading">メール本文の送信許可</h2>
    <p>一次判定と二次処理それぞれの保持条件を確認して、送信を許可します。</p>
    <div class="setup-complete">
      <strong
        >現在の許可：{policyState.policy?.enabled
          ? policyState.policy.full_email_allowed
            ? '本文全体の送信を許可済み'
            : '従来範囲のみ許可済み'
          : '停止中・未許可'}</strong
      >{#if policyState.policy?.enabled}<Button
          type="button"
          wrap
          disabled={busy}
          onclick={stop}>送信許可を停止</Button
        >{/if}
    </div>
    {#if saved}<p role="status">
        確認した条件で送信許可を保存しました。解析画面で条件を再確認してください。
      </p>{/if}
    {#if !policyState.profile}<p class="setup-feedback">
        先に AI の接続テストと有効化を行ってください。
      </p>{:else if reloadRequired || !terms}<p
        class="setup-feedback"
        role="status"
      >
        新しく許可する前に、最新の送信条件を読み直してください。
      </p>{:else if alreadyPermitted && !reviewing}<p>
        現在の有効版について、確認した条件で本文送信を許可しています。解析画面で送信条件を確認して開始できます。
      </p>
      <Button
        type="button"
        wrap
        disabled={busy}
        onclick={() => {
          reviewing = true;
          adopt();
        }}>送信条件を見直す</Button
      >{:else if form}
      {#if conflict}<div class="setup-feedback" role="status">
          <p>
            モデル・規約・保存状態が変わりました。入力と編集開始時の版を保持しています。最新条件を確認し直してください。
          </p>
          <Button wrap type="button" disabled={busy} onclick={adopt}
            >最新の条件で確認し直す（入力を破棄）</Button
          >
        </div>{/if}
      <form
        onsubmit={(event) => {
          event.preventDefault();
          void submit();
        }}
      >
        <label class="check"
          ><input
            type="checkbox"
            checked={form.values.full_email_allowed}
            disabled={busy || conflict}
            onchange={(e) =>
              edit({ full_email_allowed: e.currentTarget.checked })}
          />本文全体の送信を許可する（自動処理と新しい手動解析に必要）</label
        >
        <p class="muted">
          本文全体を一次判定・二次処理の各送信先へ送ります。範囲を変更すると、両段階の保持・学習利用条件を確認し直す必要があります。
        </p>
        <div class="setup-grid">
          <article class="setup-panel">
            <h3>
              一次判定 · {policyState.profile.primary.display_name ||
                policyState.profile.primary.model_id}
            </h3>
            {#if terms}<label
                >保持条件<select
                  disabled={busy || conflict}
                  value={form.values.primary_mode}
                  onchange={(e) =>
                    edit({
                      primary_mode: e.currentTarget.value as
                        'standard' | 'custom',
                      primary_confirmed: false,
                    })}
                  ><option value="standard"
                    >{policyState?.profile?.primary.provider === 'typesafe'
                      ? 'TypeSafe の公開条件を使う'
                      : 'Liquid AI の標準規約を使う'}</option
                  ><option value="custom">個別契約の条件を使う</option></select
                ></label
              >
              {#if form.values.primary_mode === 'standard'}<p>
                  {terms.primary.summary}
                </p>
                <p class="muted">標準規約：{terms.primary.version}</p>
                <a
                  href={terms.primary.source_url}
                  target="_blank"
                  rel="noopener noreferrer"
                  >{policyState?.profile?.primary.provider === 'typesafe'
                    ? 'TypeSafe の公開条件を確認'
                    : 'Liquid AI の標準規約を確認'}</a
                >{:else}<label
                  >個別契約の保持・学習利用条件<textarea
                    disabled={busy || conflict}
                    maxlength="500"
                    value={form.values.primary_retention}
                    oninput={(e) =>
                      edit({
                        primary_retention: e.currentTarget.value,
                        primary_confirmed: false,
                      })}></textarea></label
                >{/if}
            {:else}<p class="muted">
                個別に確認した保持・学習利用条件を記録します。アカウント固有の契約や
                ZDR を自動で保証するものではありません。
              </p>
              <label
                >一次判定の個別条件<textarea
                  disabled={busy || conflict}
                  maxlength="500"
                  value={form.values.primary_retention}
                  oninput={(e) =>
                    edit({
                      primary_retention: e.currentTarget.value,
                      primary_confirmed: false,
                    })}></textarea></label
              >{/if}
            <label class="check"
              ><input
                type="checkbox"
                checked={form.values.primary_confirmed}
                disabled={busy || conflict}
                onchange={(e) =>
                  edit({ primary_confirmed: e.currentTarget.checked })}
              />一次判定の保持・学習利用条件を確認しました</label
            >
          </article>
          <article class="setup-panel">
            <h3>二次処理 · {policyState.profile.secondary.display_name}</h3>
            <label
              >保持条件<select
                disabled={busy || conflict}
                value={form.values.secondary_mode}
                onchange={(e) =>
                  edit({
                    secondary_mode: e.currentTarget.value as
                      'standard' | 'custom',
                  })}
                ><option value="standard">接続先の標準条件を使う</option><option
                  value="custom">個別契約の条件を使う</option
                ></select
              ></label
            >
            {#if customSecondary}<p>
                現在の接続先について、個別に確認した条件を入力してください。
              </p>
              <label
                >二次処理の保持・学習利用条件<textarea
                  disabled={busy || conflict}
                  maxlength="500"
                  value={form.values.secondary_retention}
                  oninput={(e) =>
                    edit({
                      secondary_retention: e.currentTarget.value,
                      secondary_confirmed: false,
                    })}></textarea></label
              >
            {:else if policyState.profile.secondary.provider !== 'openrouter' && terms?.secondary}
              <p>{terms.secondary.summary}</p>
              <p class="muted">標準条件：{terms.secondary.version}</p>
              <a
                href={terms.secondary.source_url}
                target="_blank"
                rel="noopener noreferrer">接続先の標準条件を確認</a
              >
              <p class="muted">
                標準条件はアカウント固有の無保持契約を保証しません。個別契約がある場合は、その条件を選択して入力してください。
              </p>
            {:else if route}<p>
                <strong>{route.provider_name}</strong> · {terms?.ready
                  ? '現在の有効版と照合した ZDR 配信先'
                  : '最新の適合状態の確認が必要です'}
              </p>
              <p>
                本文を保持しない経路を必須にし、データ収集を拒否して別配信先への切り替えを禁止します。
              </p>
              <p class="muted">
                確認日時（日本時間）：{datetime(route.captured_at)}
              </p>
              <a
                href={route.source_url}
                target="_blank"
                rel="noopener noreferrer">OpenRouter の配信先情報を確認</a
              >
            {:else}<p>
                現在の有効版と一致する配信先を確認できません。無料の配信先情報を更新してください。
              </p>{/if}
            <label class="check"
              ><input
                type="checkbox"
                checked={form.values.secondary_confirmed}
                disabled={busy ||
                  conflict ||
                  (!customSecondary && !terms?.ready)}
                onchange={(e) =>
                  edit({ secondary_confirmed: e.currentTarget.checked })}
              />二次処理の配信先と保持条件を確認しました</label
            >
          </article>
        </div>
        {#if !customSecondary && !terms?.ready}<p class="setup-feedback">
            新しい許可を保存するために、現在の有効版に対応する最新の配信先情報が必要です。すでに保存した許可が配信先情報の取得時刻だけで停止することはありません。
          </p>{/if}
        <p class="muted">
          同意はこの操作で新しく確認します。過去のチェック状態は引き継ぎません。料金が不明でも、条件を確認して許可できます。
        </p>
        <ActionGroup
          class={['setup-actions', 'part-StandardMailPolicy-setup-actions']}
        >
          <Button
            wrap
            variant="primary"
            type="submit"
            class={['primary']}
            disabled={busy || !valid}>確認した条件で本文送信を許可</Button
          ><Button wrap type="button" disabled={busy} onclick={adopt}
            >確認をやり直す</Button
          >
        </ActionGroup>
      </form>
      {#if policyState.policy && !policyState.policy.standard_proof}<details
          class="setup-details"
        >
          <summary>既存の個別条件を編集</summary><Button
            wrap
            type="button"
            disabled={busy}
            onclick={() => {
              edit({
                primary_mode: 'custom',
                secondary_mode: 'custom',
                primary_retention: policyState.policy?.primary_retention ?? '',
                secondary_retention:
                  policyState.policy?.secondary_retention ?? '',
                primary_confirmed: false,
                secondary_confirmed: false,
              });
            }}>個別条件の入力へ切り替える</Button
          >
        </details>{/if}
    {/if}
  </section>{/if}
