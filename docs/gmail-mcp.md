# Gmail MCP と AI 解析の設定

## Google Cloud と接続

1. 接続する Google アカウントで利用できる OAuth 構成を確認します。Personal mode の対象は作成者本人の Google Account です。複数の Google Account や Workspace を利用する場合は、各アカウントに適用される認可と組織ポリシーを確認します。[Google の設定ガイド](https://developers.google.com/workspace/gmail/api/guides/configure-mcp-server)
2. プロジェクトで Gmail API と Gmail MCP を有効にし、Standard を確認します。Google Auth Platform の **Clients** から Web application を作成し、**Use this client for an AI-powered agent** を選択します。認可のリダイレクト先には Cycrio の API origin に `/v1/mail/oauth/callback/gmail` を付けた URL を登録します。[Gmail MCP の設定](https://developers.google.com/workspace/gmail/api/guides/configure-mcp-server)・[利用ティア](https://developers.google.com/workspace/guides/quota-usage-tiers)
3. Cycrio の **設定 → APIキー** で Gmail MCP 用の OAuth アプリを登録します。必要項目は Client ID、Client Secret、Redirect URI、Google Cloud Project ID、Standard の確認です。Google Cloud Project ID は Google に OAuth クライアントを登録した同じプロジェクトのものを使います。Cycrio 側の日次上限は既定で 4,500 units です。変更する場合は 5,000 以下に設定します。[Gmail API と MCP のクォータ](https://developers.google.com/workspace/gmail/api/guides/quotas)
4. **設定 → メール連携** から Gmail を接続し、公式認可画面で本人が同意します。Cycrio は `gmail.readonly` と本人確認用の `openid email` を要求します。旧 Gmail REST 接続には検証済みの Google 主体が保存されていないため、新しい Gmail 接続として認可します。重複排除は接続単位です。切り替える場合は旧接続で処理済みの期間を確認し、新しい接続の取り込みをその期間より後から開始します。すでに MCP で接続済みの場合は、同じ主体による再認可を受け付けます。[Google OAuth のウェブアプリ手順](https://developers.google.com/identity/protocols/oauth2/web-server)

MCP が利用できない場合、Gmail の同期とメール取得は停止します。日次上限は米国太平洋時刻の翌日、分次上限は次の分の境界まで待ちます。Google が `Retry-After` を返した場合は、その待機時間を使用します。Cycrio の内部集計と Google の使用量の差は Google Cloud の **Quotas & System Limits** で確認してください。[Gmail API と MCP のクォータ](https://developers.google.com/workspace/gmail/api/guides/quotas)

## AI への送信

1. TypeSafe 組織で ZDR を申請し、確認連絡を受け取ってから **Settings → Organization** で適用を確認します。Gmail 由来情報の学習・評価・目的外利用、保持・消去、再委託、テレメトリーへの適用範囲も確認します。二次抽出を担当する OpenRouter と配信先についても確認します。[TypeSafe の ZDR](https://help.typesafe.ai/articles/9520184411)・[Workspace AI Tools Addendum](https://workspace.google.com/terms/ai-tools/)・[Workspace のユーザーデータポリシー](https://developers.google.com/workspace/workspace-api-user-data-developer-policy)
2. TypeSafe の専用 API キーを **設定 → APIキー** に登録します。一次判定で `jev-1.14.0`、二次抽出で確認済みの OpenRouter ZDR 配信先を選びます。本番接続テストは費用に明示同意した場合にのみ合成データで実行します。TypeSafe の HTTP 402 で利用は停止し、残高確認後に管理者が明示的な合成テストで復帰を確認できます。[TypeSafe モデル](https://docs.typesafe.ai/models)・[TypeSafe のエラー仕様](https://docs.typesafe.ai/api/errors)
3. **AI の準備・送信許可** で通常のメール送信許可を設定し、Gmail 専用の適格性確認に組織 ID、各段階の確認根拠を示す参照 ID、有効期限を登録します。参照 ID には鍵、メール、契約や問い合わせの本文を入れません。適格性はポリシー版、固定モデル、両方の資格情報版、OpenRouter 配信先に紐付きます。更新、確認取り消し、有効期限切れの後は確認が置き換わるまで停止します。

## 受入と保持データ

- 実接続前に、Google Cloud の Standard、各アカウントの個別認可、TypeSafe 組織と二次配信先の確認を済ませます。最小件数でテストする場合は、本人の承認を得てから、対象ラベル・期間・内部日時・長いスレッド・再認可・バックグラウンド更新を確認します。
- Gmail の増分同期は、前回完了した時刻を基点に 48 時間の重複を持たせ、メッセージ ID で重複を避けます。初回の許可範囲、日時、ラベルを再照合します。下書きと迷惑メールは選択対象から外します。30 日を超えて同期が止まった接続は対象期間を再指定します。Google が省略を通知した場合や必要な内部日時・所属ラベルを確認できない場合は、同期位置を進めず保留します。検索のインデックス遅延や古いメールの後着は、受入で確認します。[Gmail MCP のツール定義](https://developers.google.com/workspace/gmail/api/reference/mcp)
- Gmail 接続の保持データ棚卸しは、本人の接続に対する `GET /v1/mail/accounts/{id}/gmail-retention-inventory` で確認できます。件数は現在の参照で特定できる記録です。混在出典は同じ契約に他の接続の出典があることを示します。現在の項目値や参照のない記録、外部コピーの由来は別途確認します。
- 解除や失効で確認できなくなった Gmail の出典は、新たな候補承認、出典に依存する自動反映や通知を保留します。Google Technical Information と、制限付きスコープで取得したユーザーデータ・派生値にはそれぞれの保持条件が適用されます。既存の保存値の消去、Google 側の認可取り消し、外部処理先とバックアップの消去・復元時の再適用には運用上の確認が必要です。複数のクライアントを同じ Google Cloud プロジェクトで使っている場合は、認可取り消しの影響範囲を確認します。[Workspace AI Tools Addendum](https://workspace.google.com/terms/ai-tools/)・[Google OAuth トークンの取り消し](https://developers.google.com/identity/protocols/oauth2/web-server#tokenrevoke)
