import type { ErrorCode } from './api.ts';
import { gmailConnectionReasons } from './mail-api.ts';
import { typeSafeOutcomeNames } from './ai-runtime-controller.ts';
import type {
  ProcessingPreview,
  ProcessingResult,
} from './mail-processing-api.ts';
export const typeSafeHoldTitles = {
  typesafe_rate_limited: 'TypeSafe の利用制限による待機中',
  typesafe_insufficient_balance: 'TypeSafe の残高確認待ち',
} as const;
export const processingErrors: Record<ErrorCode, string> = {
  authentication_required: 'ログインし直してください。',
  access_denied: 'この操作を利用する権限がありません。',
  dependency_unavailable:
    '受付状況を確認できませんでした。最新の状態を確認してください。',
  invalid_request: '入力条件と確認項目を確認してください。',
  conflict:
    '設定または処理状態が変わりました。入力と元の基準は保持しています。最新条件を確認してください。',
  not_found: '対象が見つかりません。最新の状態を確認してください。',
};
export const processingBlocked: Record<
  ProcessingPreview['blocked_reason'],
  string
> = {
  budget_exceeded:
    'AI の月額上限に達したため、新しい解析を停止しています。管理者に確認してください。',
  budget_unknown:
    'AI の原価を確認できないため、新しい解析を停止しています。管理者に確認してください。',
  budget_pending:
    '実行中の AI 呼び出しの原価確定を待っています。完了後に再試行してください。',
  typesafe_rate_limited: `${typeSafeOutcomeNames.typesafe_rate_limited}。待機期間が終わるまで、新しい解析を保留しています。`,
  typesafe_insufficient_balance: `${typeSafeOutcomeNames.typesafe_insufficient_balance}。管理者が残高を確認し、接続テストに成功するまで新しい解析を保留します。`,
  '': '',
  account_not_ready: '接続確認済みのアカウントが必要です。',
  credentials_required: '接続情報を更新して接続確認を行ってください。',
  reauthorization_required: gmailConnectionReasons.reauthorization_required,
  folders_required: '対象フォルダーを保存してください。',
  runtime_inactive: '管理者が先に AI 設定を有効化する必要があります。',
  policy_disabled: '管理者によるメール解析の送信許可が必要です。',
  full_email_not_allowed: '管理者による本文全体の送信許可が必要です。',
  policy_reconfirmation_required:
    '送信条件が変わりました。管理者が最新の条件を確認して、送信許可を保存してください。',
  processing_active: 'このアカウントの解析が進行中です。',
  configuration_unavailable:
    '現在の AI 設定を利用できません。管理者に確認してください。',
  gmail_ai_eligibility_required:
    'Gmail の解析には、管理者による一次判定・二次処理の送信先の適格性確認が必要です。',
};
export const processingReasons: Record<ProcessingResult['error_code'], string> =
  {
    ...gmailConnectionReasons,
    ...typeSafeOutcomeNames,
    gmail_ai_eligibility_required:
      processingBlocked.gmail_ai_eligibility_required,
    budget_exceeded:
      'AI の月額上限に達したため、解析を停止しました。管理者に確認してください。',
    budget_unknown:
      'AI の原価を確認できないため、解析を停止しました。管理者に確認してください。',
    budget_pending:
      '実行中の AI 呼び出しの原価確定を待ち、解析を保留しました。',
    '': '',
    authentication_failed: 'メール接続の認証に失敗しました。',
    tls_failed: '安全なメール接続を確立できませんでした。',
    connection_failed: 'メールサーバーに接続できませんでした。',
    timeout: '応答が時間切れになりました。',
    invalid_response: '応答の形式を確認できませんでした。',
    cancelled: '処理を取り消しました。',
    credentials_unavailable: '保存済みの接続情報を利用できません。',
    source_missing: '元のメールを取得できませんでした。',
    input_too_large: 'メールのサイズが処理可能な範囲を超えました。',
    unsupported_content: 'このメール形式は解析できません。',
    configuration_unavailable: '現在の AI 設定を利用できません。',
    execution_panic: '処理を継続できませんでした。',
    recording_failed: '結果を記録できませんでした。',
    lease_expired: '処理が中断され、結果を確認できません。',
    invalid_request: '解析要求の条件を確認できませんでした。',
    transport_error: 'AI への接続結果を確認できませんでした。',
    request_cancelled: 'AI への要求が中断されました。',
    response_read: 'AI の応答を読み取れませんでした。',
    response_too_large: '応答が取得上限を超えました。',
    invalid_json: 'AI の応答形式が正しくありません。',
    provider_http: 'AI 配信先が要求を受け付けませんでした。',
    provider_error: 'AI 配信先で処理できませんでした。',
    model_mismatch: '指定モデルと応答モデルが一致しませんでした。',
    invalid_output: '抽出結果の形式を確認できませんでした。',
    refusal: 'AI が解析結果を返しませんでした。',
    incomplete: 'AI の応答が完了しませんでした。',
    generation_mismatch: '応答の識別情報が一致しませんでした。',
    provider_unavailable: 'AI 配信先を利用できませんでした。',
  };
export const processingDate = (value: string) =>
  new Intl.DateTimeFormat('ja-JP', {
    dateStyle: 'medium',
    timeStyle: 'short',
    timeZone: 'Asia/Tokyo',
  }).format(new Date(value));
