# 開発・検証手順

Go 1.26.6以上で、リポジトリ直下から実行します。

```sh
go test -race ./...
go vet ./...
go install github.com/caddyserver/xcaddy/cmd/xcaddy@v0.4.7
xcaddy build v2.11.7 --with github.com/ayame-q/xserver-domain-caddy-wildcard-cert=.
./caddy list-modules | grep dns.providers.xserverdomain
XSERVER_DOMAIN_API_TOKEN=dummy ACME_EMAIL=you@example.com ./caddy validate --config Caddyfile
```

設定の検証には実際のAPIキーは不要です。Caddy単体で起動する場合はプロセスに環境変数を渡してください。Compose用の `.env` は自動で読み込まれません。

## 設定とAPI

[Value Domain版](https://github.com/ayame-q/value-domain-caddy-wildcard-cert)の設定読込とゾーン単位の排他制御を再利用しています。`dns xserverdomain` は `XSERVER_DOMAIN_API_TOKEN` を使用します。別の環境変数を使う場合は `dns xserverdomain {env.MY_API_KEY}` またはブロック内の `api_token {env.MY_API_KEY}` を指定します。JSONでは `{"name":"xserverdomain","api_token":"{env.MY_API_KEY}"}` です。

[ドメインAPI](https://developer.xserver.ne.jp/api/domain/)の対象は契約ドメインまたはDNS編集可能な外部連携ドメインです。サーバー管理APIは使用しません。

- Bearer認証で `GET /v1/domain/{domain_name}/dns` を実行し、相対名・TXT・値を照合します。対象は `_acme-challenge` とその下位名（例 `_acme-challenge.sub`、最大64文字）、値は引用符なしのbase64urlです。
- 同じ値があれば追加済みとして返します。なければ同じパスにPOSTします。新規TTLは同名TXTがあればそのTTL、なければ60秒です。削除は一致したIDのみに `DELETE /v1/domain/{domain_name}/dns/{dns_id}` を実行します。
- ロック待ちと通信を合わせて1操作30秒が上限です。複数件の処理は途中まで成功することがあります。再実行時は一覧を取得し直します。通信断で追加結果が不明になった場合は、残ったTXTを確認してください。
- APIキーや応答本文をエラーに含めません。DNS反映の待機時間はCaddyfileの `propagation_delay` と `propagation_timeout` で調整します。

実DNSでの発行は[README](../README.md)のstaging手順を使います。発行前後でDNS一覧を比較し、同じボリュームで再起動して証明書のシリアルが変わらないことを確認してください。更新時期を迎えた後の自動更新は別に検証します。
