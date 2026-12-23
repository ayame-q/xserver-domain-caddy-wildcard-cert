# xserver-domain-caddy-wildcard-cert

XServerドメインの公式DNSでDNS-01認証を行うCaddyプラグインです。
Let's Encryptのワイルドカード証明書の取得・保存・自動更新とDNS反映待ちはCaddyが行います。

## 必要条件

- XServerドメインのネームサーバー（`ns1.xdomain.ne.jp` ～ `ns3.xdomain.ne.jp`）を使い、ドメインAPIでDNSを編集できるドメイン
- 対象ドメインの「DNS」読み取り・書き込みを許可した[APIキー](https://www.xserver.ne.jp/manual/man_tool_api.php)。指定ドメインのみ・カスタム権限を推奨します。
- Docker Compose

**ドメインプロテクションが有効な場合、DNSの参照・変更はともに403になります。** 初回発行後に有効にすると自動更新もできません。キーの有効期限や接続元IP制限も確認してください。[公式ドメインAPI仕様](https://developer.xserver.ne.jp/api/domain/)

## 使い方

```sh
git clone https://github.com/ayame-q/xserver-domain-caddy-wildcard-cert.git
cd xserver-domain-caddy-wildcard-cert
cp .env.example .env
chmod 600 .env
```

`.env`にXServerのAPIキーと、Let’s Encryptのアカウントに登録する連絡先メールアドレスを設定します。既定の発行先は本番です。初回検証では起動前に下記のstaging設定も追加してください。

```dotenv
XSERVER_DOMAIN_API_TOKEN=your-api-key
ACME_EMAIL=you@example.com
```

[Caddyfile](Caddyfile)の `*.example.com`、`app.example.com`、転送先 `192.168.1.10:3000` を変更します。転送先はコンテナから到達できるアドレスを指定してください。ワイルドカードに親ドメイン自体は含まれません。

```caddyfile
# *.example.com ブロック内
@app host app.example.com
handle @app {
 reverse_proxy 192.168.1.10:3000
}
handle {
 respond "Not Found" 404
}
```

[Dockerfile](Dockerfile)はxcaddyでプラグインを組み込みます。[Compose例](docker-compose.yml)は80/TCP、443/TCP・UDPを公開し、証明書と秘密鍵を名前付きボリュームの `/data` に保存します。公開用DNSとポートの転送を別途設定してください。

```sh
docker compose up -d --build
docker compose logs -f caddy
```

## Let's Encrypt stagingでの検証

起動前に `.env` の次の2行を変更します。既存の本番がある場合は別プロジェクト・別ポートで試してください。stagingでも実際のDNSにTXTが追加されます。

```dotenv
ACME_CA=https://acme-staging-v02.api.letsencrypt.org/directory
CADDY_DATA_VOLUME=xserver-domain-caddy-staging
```

上記の起動コマンドを実行し、発行後に次のコマンドで発行者がstaging、SANが `*.example.com` であることを確認します。テスト証明書はブラウザから信頼されません。DNS設定で認証用TXTが削除され、既存の値とTTLが維持されたことも確認してください。

```sh
openssl s_client -connect 127.0.0.1:443 -servername app.example.com </dev/null 2>/dev/null |
  openssl x509 -noout -issuer -dates -ext subjectAltName
```

本番へ移すときは2行を [.env.example](.env.example) の本番値に戻し、`docker compose up -d --force-recreate` で反映します（短時間の停止あり）。運用中の証明書ボリュームは維持してください。

## 注意点

- [公式API v1](https://developer.xserver.ne.jp/api/domain/) で認証用TXTを1件ずつ追加・削除します。同名の別の値や既存のTTLは変更しません。
- 同一プロセスではゾーンごとに直列化します。別プロセスや管理画面から同じ認証レコードを同時編集すると、重複追加や一覧取得後に内容が変わったIDの削除が起こり得ます。
- APIキーはCaddyfileに直接書かず、`.env` や環境変数を利用してください。環境変数を展開したCompose設定の出力を共有しないでください。

[開発・検証手順](docs/development.md) · [検証記録](docs/verification.md) · [MIT License](LICENSE)
