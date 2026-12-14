# 初期設定ガイド

[READMEへ戻る](../README.md)

アプリにログインするための設定、運用者によるAI・OAuthアプリの準備、本人によるメール接続の順に進めます。起動方法は[README](../README.md#ローカルで起動する)を参照してください。

## 1. Googleログインと利用許可

ClerkでCycrio用の開発インスタンスを作り、Googleログインだけを有効にします。メールOTP・パスワード・電話などのログイン方法はClerk側でも無効にしてください。

```sh
make configure-auth
```

対話入力するのはClerkの**Publishable Key**とフロントのoriginです。標準のoriginは`http://localhost:3100`です。ClerkのSecret API Keyは不要です。

設定はGit対象外の`.local/bootstrap.json`に保存され、APIとWorkerが再起動します。APIは設定したClerkインスタンスの公開JWKSでセッションを検証します。

WebでGoogleログインすると、初回は利用許可待ちになります。表示される本人のClerkユーザーIDを使い、最初の管理者を許可します。

```sh
make grant-admin USER_ID=user_example
```

`user_example`は実際のClerkユーザーIDへ置き換えてください。利用許可を再確認すると、管理者用の設定が表示されます。最初にアクセスした人へ自動で管理者権限を与える仕組みはありません。

利用者の追加・停止も運用CLIから行います。

| コマンド                                 | 内容                     |
| ---------------------------------------- | ------------------------ |
| `make allow-user USER_ID=user_example`   | 一般ユーザーの利用を許可 |
| `make revoke-admin USER_ID=user_example` | 管理者権限を解除         |
| `make disable-user USER_ID=user_example` | 利用を停止               |

アプリへのGoogleログインは、Gmailの読み取り同意を代替しません。

退会時のClerkユーザー削除には、管理者の「APIキー」でClerk Backend APIのSecret Keyを登録し、「外部連携」で同じインスタンスIDを設定します。Webhook署名鍵とは別のキーです。Secret KeyはDBへ暗号化保存し、環境変数には追加しません。未登録・無効化・Clerk障害時もCycrio内の削除は進み、Clerk側は設定復旧後に再試行します。詳細は[退会とデータ削除](user-erasure.md)を参照してください。

## 2. 管理者がAIを準備する

管理者設定は、一般ユーザーからは操作できません。設定を保存するだけでは有料の接続テストを実行しません。

| 画面                               | 役割                                                                           |
| ---------------------------------- | ------------------------------------------------------------------------------ |
| API キー `/settings/credentials`   | 使用するAIサービスのキー、メールOAuthアプリ、Webhook署名鍵の登録・更新・無効化 |
| モデルカタログ `/settings/catalog` | モデル一覧の同期、価格と変更履歴、価格調査、モデルの整理                       |
| AI の準備・送信許可 `/settings/ai` | モデル・料金・実行条件の保存、接続テスト、有効化、送信許可の確認               |
| AI 利用原価 `/settings/usage`      | 月別・使用ユーザー別・メール接続別の内訳と呼び出し履歴                         |

### APIキーとモデル一覧

「API キー」で、一次判定に使うTypeSafeまたはLiquid AIと、二次処理に使うOpenRouter / OpenAI / Anthropicのキーを登録します。Gmailは固定のTypeSafe Jev 1.14と適格性を確認したOpenRouter ZDR配信先を使います。使用するサービスのキーだけを登録します。秘密値は暗号化してDBへ保存され、平文では再表示できません。 [Gmail MCPとAI送信の設定](gmail-mcp.md)

モデル一覧と価格は管理画面のカタログから扱います。

| プロバイダー                   | 現在の取得・管理方法                                       |
| ------------------------------ | ---------------------------------------------------------- |
| OpenRouter                     | 公開Models APIからモデル情報・価格を同期                   |
| TypeSafe                       | 登録したAPIキーでモデル一覧を同期。一次判定は固定のJev 1.14を使用し、価格は出典付きの価格版として管理 |
| Liquid AI                      | 登録したAPIキーでモデル一覧を同期。`d1.2` と `d1.2-ultra` の参照価格を公開料金から補完 |
| OpenAI / Anthropic             | 登録したAPIキーでモデル一覧を同期。APIにない価格は別途管理 |

一次判定の候補では、TypeSafe の最新安定版 `jev-1.14.0` と Liquid AI の `d1.2`、`d1.2-ultra` を先に表示します。Liquid AI の最新版が見当たらない場合は、**モデルカタログ → 同期・更新 → Liquid AI → 今すぐ同期を依頼** を選びます。標準版 `d1.2` の入力は100万トークンあたり0.02 USD、`d1.2-ultra` は0.042 USDです。どちらも入力のみ課金されます。 [TypeSafe の現行モデル](https://docs.typesafe.ai/models)・[Liquid AI のモデルと料金](https://docs.liquid.ai/lfm/models/decision-models)

「価格調査」では、調査に使うプロバイダーとモデルを指定し、Web検索テストを確認してから公式情報に基づく価格調査を実行できます。手動の価格設定にも対応しています。モデルや価格の変更は履歴に残り、過去の価格版を上書きしません。

OpenAI・Anthropic・Liquid AIの調査対象は最大16モデルずつまとめて調査します。通常調査ではWeb検索を利用でき、実行は任意です。Cycrio独自の検索回数や検索先の上限は設定せず、応答で確認できた使用量を記録します。定期調査は設定した実行間隔に従い、利用する調査モデルは検索で選べます。 [モデル料金の全件調査](price-research.md)

価格不明と0円は別の状態です。参考価格を保存しても、過去の実利用原価は書き換わりません。価格調査・接続テストは外部APIの利用料金が発生する操作として確認してください。

### 接続テストと有効化

1. 「AI の準備・送信許可」の「モデル・料金」で一次・二次モデルを選びます。
2. 配信先・価格・実行条件を確認し、下書きを保存します。
3. テスト送信と課金を確認して、合成メールによる接続テストを実行します。
4. 成功したテストの設定版を有効化します。
5. 本文の配信先と保持・学習利用条件を確認し、送信許可を設定します。

有効にできる実行設定は1つで、一次モデルは全接続で共通です。Gmail の取り込みには Jev が必要です。一次に Liquid AI を使う構成へ切り替える場合も、対象モデルで接続テストと有効化を行います。

OpenRouterでは条件に適合する配信先を選びます。二次の確認欄が押せないときは **配信先情報を無料で更新** を押して、表示された条件を確認してください。直接接続ではサービスごとの保持・学習利用条件を確認します。Gmailの取り込み・解析に進む場合は、管理者が続けて **Gmail 由来データの送信先の適格性** を保存します。 [Gmail の送信許可の手順](gmail-mcp.md#ai-への送信)

原価画面では取得できたプロバイダー報告額と、固定した価格版・使用量からの推定額を区別します。不明な料金は0円に変換しません。管理者のテストと利用者のメール処理も区別して記録します。

料金調査も、トークン料金と検索料金を合算してシステム処理の推定原価に含めます。古い調査の原価を再計算する手順と、不足データ・検索料金配賦の扱いは[料金調査の原価](price-research.md#調査にかかった原価)を参照してください。

### 外部サービスロゴ

管理者は「設定 → API キー → Logo.dev」で、Logo.devのSecret key（`sk_`で始まる値）を登録できます。Communityプランで商用利用する場合は、Logo.devの管理画面に出典リンクを掲載した公開ページを登録します。[APIキーの発行](https://www.logo.dev/docs/platform/api-keys)・[出典リンクの要件](https://www.logo.dev/docs/platform/attribution)

利用者はサブスクの作成・編集で、公式サイトのドメイン（例 `example.com`）を入力できます。ドメインが分からない場合は「Logo.devでロゴを探す」を押し、候補の名称とドメインを確認して選びます。既存プリセットを優先し、外部画像を取得できない場合は汎用アイコンを表示します。取得済みのロゴはCycrioで最大30日間再利用します。画像の取得には外部APIの利用枠を消費します。[Logo.devの料金と自前配信条件](https://www.logo.dev/pricing)

新規登録で「サービス名からロゴ候補を自動検索する」を有効にすると、プリセットも公式ドメインもないサブスクの候補が表示されます。初期設定はオフです。確認待ちのメールから新規登録する場合も、フォームのサービス名がLogo.devに送られます。表示された候補は、利用者が選んでサブスクを保存すると登録されます。ドメインは空欄でも保存でき、自動検索は同じ登録画面でオフにできます。

## 3. メールOAuthアプリを準備する

Gmail / Google Workspace・Outlookを使う場合は、管理者が各サービスでOAuthアプリを作成し、**設定 → API キー** に登録します。本人はメール連携の画面から認可します。

| 接続                     | OAuthアプリの準備                                                                                       |
| ------------------------ | ------------------------------------------------------------------------------------------------------- |
| Gmail / Google Workspace | Gmail APIとGmail MCPを有効化し、AIエージェント用のWeb OAuthクライアントを作成。[構成と受入手順](gmail-mcp.md) |
| Outlook.com / Hotmail    | Microsoft Entraで個人Microsoftアカウント用のアプリを登録。[設定手順](#outlook-の-microsoft-entra-設定) |

| 接続    | 使用する権限                                             | ローカルのRedirect URI                                 |
| ------- | -------------------------------------------------------- | ------------------------------------------------------ |
| Gmail   | `gmail.readonly` と接続本人を確認する `openid email`      | `http://localhost:8090/v1/mail/oauth/callback/gmail`   |
| Outlook | Microsoft Graphの委任された`Mail.Read`と`offline_access` | `http://localhost:8090/v1/mail/oauth/callback/outlook` |

Redirect URIには環境ごとの **API コールバック** を使い、外部サービス側とCycrio側で完全に一致させます。本番では `https://api.cycrio.com/v1/mail/oauth/callback/gmail` と `https://api.cycrio.com/v1/mail/oauth/callback/outlook` を使います。

### Outlook の Microsoft Entra 設定

1. Microsoft Entra 管理センターで **Entra ID → アプリの登録 → 新規登録** を開きます。サポートされているアカウントの種類は **個人用 Microsoft アカウントのみ** を選びます。Cycrio はこの用途の `consumers` エンドポイントに接続します。 [アプリの登録](https://learn.microsoft.com/entra/identity-platform/quickstart-register-app)
2. **認証 → プラットフォームの構成 → Web** に対象環境のRedirect URIを追加します。**API のアクセス許可** で Microsoft Graph の委任された `Mail.Read` を追加します。Cycrio は認可時に `offline_access` も要求します。 [Microsoft Graph 用のアプリ登録](https://learn.microsoft.com/graph/auth-register-app-v2)・[Graph のアクセス許可](https://learn.microsoft.com/graph/permissions-reference#mailread)
3. **概要** の **アプリケーション（クライアント）ID** を取得します。**証明書とシークレット** でクライアントシークレットを作成し、表示された **値** を控えます。その2項目とRedirect URIを、Cycrioの **設定 → API キー → Outlook.com / Hotmail** に保存します。

`unauthorized_client` が出る場合は、登録したClient IDに対応するEntraアプリが個人アカウントをサポートしているか確認します。本番からlocalhostに戻る場合は、Cycrio本番の **Outlook.com / Hotmail** に保存したRedirect URIを、EntraのWeb用Redirect URIと照合します。設定を保存してからメール連携の認可を始め直してください。 [Microsoft のサインイン先と対応アカウント](https://learn.microsoft.com/troubleshoot/entra/entra-id/app-integration/error-code-aadsts50020-user-account-identity-provider-does-not-exist#cause-3-used-the-wrong-endpoint-personal-and-organization-accounts)

## 4. 本人がメールを接続する

「設定」→「メール連携」から接続を追加します。管理者も、この画面では自分のメールだけを扱います。

- Gmail / Google Workspace・Outlookは、公式の認可画面で本人のメール読み取りを許可します。
- Fastmailは、完全なメールアドレスとメール用の専用アプリパスワードを登録します。
- IMAPはプリセットを選ぶか、公開サーバー名・ポート・ログイン情報を指定します。プロバイダーごとの準備条件は画面の案内に従ってください。

IMAPの接続先は993の暗黙TLS、または143の必須STARTTLSです。証明書とホスト名を検証し、localhost・プライベートIP・自己署名証明書には接続しません。

保存・認可後は接続を確認し、解析対象のフォルダーまたはラベルを選びます。「メールから取り込む」で期間と送信範囲を確認し、本文送信に同意して開始します。Gmailで検索結果の一部除外が通知された場合は、返されたメールを取り込み、履歴に注意を表示します。 [Gmail の取り込みとトラブルシュート](gmail-mcp.md#取り込みとトラブルシュート)

「連携を解除」した接続は、メール連携の設定から再接続できます。不要になった接続は、解除後に「接続設定を削除」を選びます。保存した接続資格情報を消去し、登録枠を空けます。取り込み・解析の履歴は「確認が必要」→「取り込み履歴」から参照でき、契約に紐付けた出典も保持します。

## 5. 取り込み後の確認

接続したメールをサイドバーから選ぶと、その接続の取り込み履歴と集計を確認できます。取得済み・解析済み・処理待ち・候補・登録済み契約・失敗は別々に集計します。

抽出した候補は「確認が必要」から確認します。新規登録、既存サブスクへの紐付け、不要な候補の除外ができます。関連メールをまとめた確認や、一括選択・除外にも対応しています。

失敗分の再試行と、処理済みメールの再解析は取り込み履歴から実行します。再解析はメールを再取得してAIへ再送するため、再課金を伴います。結果不明の呼び出しは既に課金されている可能性があり、明示的な確認なしに再送しません。承認済み・除外済みなどの保護対象は、一括再解析で上書きしません。

自動取り込み由来のメールを個別に再試行した場合も、元の自動取り込み履歴にまとめて表示します。過去の復旧処理による再試行も、保存された元の処理結果への参照を辿れる場合は同じ扱いです。自動設定を更新していても元の設定世代に紐付け、再試行の取消では未送信分の直前の結果を表示します。

全文送信が許可された解析では、Liquid `d1.1`、`d1.2`、`d1.2-ultra` を使い、正規化した本文だけで250,000バイトを超える場合に一次判定を省略します。既に許可された二次解析モデルへ全文を渡し、分類は `uncertain` として記録します。本人の予算判定と原価記録は実際に行った二次呼び出しに適用します。本文が二次モデルの入力上限にも収まらない場合は失敗として扱います。250,000バイト以下でも、指示や選択肢を含むトークン上限に達する場合があります。 [Liquid AI の入力上限](https://docs.liquid.ai/lfm/models/d1#models)

## 任意設定：ResendとWebhook

メール取り込みの開始にResendは不要です。「メール送信・外部イベント」では、管理者本人への固定テストメールと配信結果を確認できます。テストメールの準備には、Resend資格情報・送信元・ClerkインスタンスIDを登録します。本人の宛先は、署名付きClerk Webhook、またはClerk Backend APIキーを登録して「本人の確認済みメールを同期」から取得できます。後者は外部からのWebhook受信が不要なため、ローカル環境でも使えます。同期だけではメールを送信せず、確認済みのメインメール以外は宛先に使いません。

メール通知を利用する場合は、本人の通知設定でメール通知への同意と種類ごとのメール通知を有効にします。管理者以外の利用者の宛先自動同期や、Clerk側の停止・削除の自動反映にはWebhookを使います。時刻は日本時間です。宛先を任意入力することはできません。

Clerk / ResendのWebhookや宛先同期、暗号化鍵の保管は[運用ガイド](operations.md)を参照してください。

## 任意設定：OneSignalとPWA

Pushは既存の`CYCRIO_ENV=production`でのみ有効です。開発環境では「この環境ではPush通知を利用できません」と表示され、実OneSignalへの登録・配信は行いません。App IDやAPI keyのための環境変数は追加しません。実機受入はHTTPSの本番サイト`https://cycrio.com`で行います。

1. OneSignalでCycrio用アプリを作り、`Settings > Push & In-App > Web`から**Custom Code**を選びます。Site NameをCycrio、Site URLを`https://cycrio.com`の正確なoriginにします。`www`など別originと混在させません。[公式Custom Code設定](https://documentation.onesignal.com/docs/en/web-push-custom-code-setup)に従ってWebプラットフォームを保存します。
2. **Typical Siteは使用しません。** 固定SDKではTypical Siteのdashboard設定で初期化オプションが置き換えられるため、本人操作後の許可・自動prompt/welcome無効化をコードで管理するCycrioにはCustom Codeが必要です。自動再購読、自動prompt、welcome通知を有効にせず、管理画面の案内コードをHTMLへ追加しません。
3. 同じアプリの`Settings > Keys & IDs`でApp IDと**App API key**を取得します。Organization API keyや一覧のKey IDは使用しません。App API keyの値は作成・更新時だけ表示されます。[公式Keys & IDs](https://documentation.onesignal.com/docs/en/keys-and-ids)を参照してください。
4. Cycrioへ管理者でログインし、「設定」→「API キー」（`/settings/credentials`）→「OneSignal」を開きます。`App ID`と`API key`を別々の欄へ入力して保存します。既存の資格情報管理で暗号化・版管理・監査し、保存後の秘密値を再表示しません。通常利用者はこの画面を操作できません。
5. 本人が「設定」→「通知」（`/settings/notifications`）でPushへの同意と種類別設定を保存し、「この端末でPush通知を有効にする」を選びます。手順と実機受入項目は[通知ガイド](notifications.md#pwaと端末の設定)に従ってください。

SDK版160800の原本・LICENSE・SHA256はリポジトリに固定しています。`npm` lifecycleとブラウザーfixtureがハッシュを検証し、`/vendor/onesignal/160800/`と`/OneSignalSDKWorker.js`を生成します。OneSignalのダウンロードZIPを手動コピーする必要はありません。root workerはローカルの固定`OneSignalSDK.sw.js`だけをimportし、独自のオフラインキャッシュを追加しません。

デプロイ後は`/OneSignalSDKWorker.js`と固定SDKのURLが認証・redirect・HTML fallbackを介さずJavaScriptのMIMEで返ること、`/site.webmanifest`が`id: /`・`scope: /`・`display: standalone`であることを確認します。iPhoneはホーム画面に追加したアプリから許可します。一般のSafariタブからの許可操作や、OneSignalの受付結果だけでは実機受入は完了しません。

### 鍵の更新・停止

同じApp IDの鍵更新は、「API キー」のOneSignalへ新しいApp API keyと同じApp IDを保存します。登録済み端末は維持します。OneSignalで別の鍵を作成し、Cycrioを更新して新しい配信を確認してから旧鍵を失効させると、切替中の障害を抑えられます。OneSignalの既存鍵を直接rotateした場合は旧値が直ちに使えなくなるため、Cycrioも更新してください。

CycrioのOneSignal資格情報を「無効化」するとPushの利用を停止します。再登録しても無効化した旧版は復活せず、旧版の端末を自動復活させません。App IDを変更した場合も旧Appの端末を停止します。ページを再読み込みし、本人が新しいAppで端末を登録してください。送信結果が`unknown`となった過去の通知は、設定復旧後も自動再送しません。個別端末だけを止める場合は本人の通知設定の端末一覧を使います。
