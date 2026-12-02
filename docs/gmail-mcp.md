# Gmail MCP と AI 解析の設定

Cycrio は Gmail MCP を読み取り専用で使います。管理者は Google Cloud の OAuth アプリと AI への送信条件を設定します。本人は「設定 → メール連携」で Gmail を認可し、ラベルを選びます。接続確認とラベル選択は、AI の送信条件を確認する前でも行えます。

## Google Cloud と接続

1. Google Cloud で対象プロジェクトを選び、Gmail API と Gmail MCP API を有効にします。作成者本人の Google アカウントだけで使う場合は Personal mode を利用できます。複数ユーザーや Google Workspace で使う場合は、対象者に合わせて同意画面・公開状態・組織ポリシーを設定します。 [Google Workspace MCP の設定](https://developers.google.com/workspace/guides/configure-mcp-servers)
2. Google Auth Platform の **Clients** で **Web application** を作成し、**Use this client for an AI-powered agent** を選択します。Authorized redirect URIs に対象環境の API コールバックを登録します。本番は `https://api.cycrio.com/v1/mail/oauth/callback/gmail`、標準のローカル開発環境は `http://localhost:8090/v1/mail/oauth/callback/gmail` です。 [Gmail MCP の設定](https://developers.google.com/workspace/gmail/api/guides/configure-mcp-server)
3. Cycrio の **設定 → API キー → Gmail MCP** に、下表の値を入れて保存します。 [Gmail MCP の利用枠](https://developers.google.com/workspace/gmail/api/guides/quotas)
4. 本人が **設定 → メール連携** から Gmail を追加し、Google の認可画面で許可します。Cycrio は読み取り用の `gmail.readonly` と本人確認用の `openid email` を要求します。認可後に接続確認を行い、対象のラベルを選びます。 [Google OAuth のウェブアプリ手順](https://developers.google.com/identity/protocols/oauth2/web-server)

| 入力欄 | 入力する値 |
| --- | --- |
| Client ID / Client Secret | Google Auth Platform で作った AI エージェント用 Web クライアントの ID と秘密値 |
| Redirect URI | Google 側の Authorized redirect URIs と完全に一致する API コールバック |
| Google Cloud プロジェクト ID | 上のクライアントを作成したプロジェクトの ID。6〜30 文字で、英小文字から始まり、英小文字・数字・ハイフンを使います。末尾は英小文字か数字です |
| 日次の利用上限（リクエスト単位） | 空欄なら 4,500。指定する場合は 1〜5,000 の整数 |
| Standard ティアの確認 | 対象プロジェクトが Standard であることを確認してチェック |

旧 Gmail REST 接続から移行するときは、新しい Gmail MCP 接続を追加します。重複排除は接続単位なので、旧接続で処理済みの期間を確認し、新しい接続の開始日はその期間より後に設定します。Gmail MCP で接続済みなら、既存の接続から同じ Google アカウントで再認証できます。

## AI への送信

1. TypeSafe 組織で ZDR を申請し、確認連絡を受け取ってから **Settings → Organization** で適用と組織 ID を確認します。TypeSafe、OpenRouter、選択する二次配信先について、Gmail 由来データの保持・消去、例外的に保持する条件、学習・評価や目的外利用、再委託、テレメトリーの適用範囲を確認して記録します。 [TypeSafe の ZDR](https://help.typesafe.ai/articles/9520184411)・[OpenRouter の ZDR](https://openrouter.ai/docs/guides/features/zdr)・[Workspace AI Tools Addendum](https://workspace.google.com/terms/ai-tools/)・[Workspace のユーザーデータポリシー](https://developers.google.com/workspace/workspace-api-user-data-developer-policy)
2. **設定 → API キー** に対象組織の TypeSafe キーと OpenRouter キーを保存します。**AI の準備・送信許可 → 1 モデル・料金** で一次に TypeSafe Jev 1.14（`jev-1.14.0`）、二次に OpenRouter のモデルと確認済み ZDR 配信先を選んで保存します。
3. **2 接続確認** で合成メールの送信と費用を確認してテストし、**成功したテストの版を有効化** を押します。TypeSafe が残高不足（HTTP 402）を返した場合は残高を確認し、管理者が費用に同意して合成テストで復帰を確認します。 [TypeSafe のエラー仕様](https://docs.typesafe.ai/api/errors)
4. **3 送信許可** で両段階の保持・学習利用条件を確認し、**確認した条件で本文送信を許可** を押します。二次の確認欄が押せない場合は、欄の手前にある **配信先情報を無料で更新** を押し、表示された配信先と保持条件を確認します。配信先情報の更新はメタデータ取得です。
5. 同じ画面の **Gmail 由来データの送信先の適格性** に次の値を入力します。両方の確認欄にチェックして **Gmail の適格性を保存** を押し、**確認済み** を確認します。これは Gmail の取り込み・解析を有効にするための管理者設定です。

| 入力欄 | 入力する値 |
| --- | --- |
| TypeSafe の組織 ID | 対象の TypeSafe 組織の **Settings → Organization** に表示される ID |
| TypeSafe の確認根拠 ID | 組織の ZDR 適用と保持条件を確認した問い合わせ番号や記録の ID |
| OpenRouter の確認根拠 ID | 固定したモデル・配信先の ZDR と保持条件を確認した問い合わせ番号や記録の ID |
| 確認の有効期限（日本時間） | 同じ条件を再確認する将来の日と時刻 |

確認根拠 ID には、根拠を参照できる番号だけを入力します。適格性はモデル・資格情報・配信先・送信許可の版に紐付きます。変更で条件が一致しなくなった場合や、有効期限切れ・確認の取り消し後は、最新の条件を確認して再保存します。

## 取り込みとトラブルシュート

「メールから取り込む」で Gmail を選び、初回の期間と送信条件を確認して開始します。増分同期は前回完了時点に 48 時間の重複を持たせ、メッセージ ID で重複を避けます。取得したメッセージの内部日時とラベルを確認し、下書きと迷惑メールを対象から外します。30 日を超えて同期が止まった接続は対象期間を再指定します。

| 画面の表示・症状 | 確認すること |
| --- | --- |
| API キー・Ping URL・OAuth アプリ等の入力条件エラー | Gmail MCP の登録欄で、プロジェクト ID、両方のクライアント情報、コールバック、日次上限、Standard の確認を上表と照合します |
| 認証に失敗、または再認証が必要 | Gmail API と Gmail MCP API、OAuth クライアントの AI エージェント設定、コールバックを確認します。Gmail MCP 接続済みなら同じ Google アカウントで再認証し、接続確認をやり直します |
| 最新の適合状態の確認が必要 | **配信先情報を無料で更新** で OpenRouter の情報を確認します。候補に表示されなくなった場合は、モデル・配信先を選び直して接続テストと送信許可を確認します |
| Gmail の適格性が未確認・再確認が必要 | 一次が Jev 1.14、二次が確認済みの固定 OpenRouter ZDR 配信先で有効化され、通常の送信許可が保存されていることを確認します。そのうえで Gmail の適格性を保存します |
| Gmail MCP の利用枠に達した、再試行予定が出た | 自動取り込みは表示時刻以降に再試行します。失敗扱いになったメールの解析は、利用枠の回復後に取り込み履歴から再試行できます |
| Gmail の検索結果に含まれないメールがある可能性 | Google が検索で返したメールを取り込みます。取り込み状況と履歴に検索結果が一部である可能性を表示します |
| 設定の確認が必要 | 取り込み画面の理由に沿って、接続・ラベル・AI の有効版・送信許可などを確認し、表示された開始操作を行います |

Cycrio の日次利用枠は米国太平洋時間の午前 0 時に切り替わり、内部の分次上限は次の分の境界まで待ちます。Google から `Retry-After` が返った場合は指定された時間を待ちます。Google 側の使用量は Google Cloud の Gmail MCP API の **Quotas & System Limits** で確認できます。 [Gmail API と MCP のクォータ](https://developers.google.com/workspace/gmail/api/guides/quotas)

Google が検索結果の一部除外を通知した場合も、返された範囲でページ取得と取り込みを続けます。個別のメール・スレッドで必要な内部日時や所属ラベル、本文を確認できない場合は、その取得を保留または失敗として扱います。旧版で検索結果の除外を理由に止まった接続は、保存済みの条件が現在も有効であれば **自動処理を再開** できます。 [Gmail MCP の検索結果と除外](https://developers.google.com/workspace/gmail/api/reference/mcp/tools_list/search_threads#output-schema)

## 受入と保持データ

- 実接続前に、Google Cloud の Standard、各アカウントの個別認可、TypeSafe 組織と二次配信先の確認を済ませます。最小件数でテストする場合は、本人の承認を得てから、対象ラベル・期間・内部日時・長いスレッド・再認可・バックグラウンド更新を確認します。
- 初回取り込みと新着確認の履歴、取得件数、部分的な検索結果の表示、解析の完了を確認します。検索のインデックス遅延や古いメールの後着も受入で確認します。 [Gmail MCP のツール定義](https://developers.google.com/workspace/gmail/api/reference/mcp)
- Gmail 接続の保持データ棚卸しは、本人の接続に対する `GET /v1/mail/accounts/{id}/gmail-retention-inventory` で確認できます。件数は現在の参照で特定できる記録です。混在出典は同じ契約に他の接続の出典があることを示します。現在の項目値や参照のない記録、外部コピーの由来は別途確認します。
- 解除や失効で確認できなくなった Gmail の出典は、新たな候補承認、出典に依存する自動反映や通知を保留します。Google Technical Information と、制限付きスコープで取得したユーザーデータ・派生値にはそれぞれの保持条件が適用されます。既存の保存値の消去、Google 側の認可取り消し、外部処理先とバックアップの消去・復元時の再適用には運用上の確認が必要です。複数のクライアントを同じ Google Cloud プロジェクトで使っている場合は、認可取り消しの影響範囲を確認します。[Workspace AI Tools Addendum](https://workspace.google.com/terms/ai-tools/)・[Google OAuth トークンの取り消し](https://developers.google.com/identity/protocols/oauth2/web-server#tokenrevoke)
