# 請求予定の外部 API

API トークンを使って、連携先のサーバーや CLI から本人のサブスクの次回決済・更新予定を取得できます。

## トークンを発行する

Cycrio にログインし、**設定 → API トークン** で用途が分かる名前を入力して発行します。トークンの値が表示されるのは発行時の一度だけです。連携先のシークレット設定に保存し、不要になったトークンは同じ画面で失効させます。

トークンは発行した本人の請求予定に読み取りアクセスできます。別の連携先にはそれぞれのトークンを発行すると、使わなくなった連携だけを失効できます。

## 決済・更新予定を取得する

`GET /v1/external/subscriptions/upcoming` に `Authorization: Bearer <APIトークン>` を付けます。`days` は 1〜365 の整数で、省略時は 30 です。

本番の API を `curl` で呼ぶ例です。`CYCRIO_API_TOKEN` は実行環境のシークレット設定から読み込みます。

```sh
curl --fail-with-body \
  -H "Authorization: Bearer ${CYCRIO_API_TOKEN}" \
  'https://api.cycrio.com/v1/external/subscriptions/upcoming?days=30'
```

```json
{
  "from": "2026-12-02",
  "until": "2027-01-01",
  "timezone": "Asia/Tokyo",
  "upcoming": [
    {
      "subscription_id": "11111111-1111-4111-8111-111111111111",
      "service": "Netflix",
      "display_name": null,
      "plan": "Standard",
      "date": "2026-12-12",
      "amount": "1590",
      "currency": "JPY",
      "next_billing_mode": "manual",
      "annual_renewal": false,
      "status": "active",
      "logo_url": "https://cycrio.com/service-logos/netflix.svg"
    }
  ]
}
```

期間は日本時間の `from` を含み、`until` を含みません。Cycrio の「請求予定」と同じ基準で、条件に合う各サブスクの次回分を日付の近い順に返します。`next_billing_mode` が `automatic` の日付は推定、`manual` は本人の指定です。`amount` は元の通貨建ての小数文字列です。金額・通貨やロゴを確認できない場合は、それぞれ `null` になります。予定がなければ `upcoming` は空配列です。 [請求予定の計算](reports.md#請求予定)

トークンが無効または失効済みの場合は HTTP 401、期間指定が不正な場合は HTTP 400 を返します。
