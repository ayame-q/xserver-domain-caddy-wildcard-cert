# 検証記録

2026-12-23、macOS arm64、Go 1.26.6、xcaddy 0.4.7、Caddy 2.11.7、libdns 1.1.1。

| 項目 | 結果 |
| --- | --- |
| [ドメインAPI](https://developer.xserver.ne.jp/api/domain/) | v1のBearer認証、DNS権限、対象NS、GET・POST・ID指定DELETEを確認 |
| 模擬API・race検査 | 3回成功。24個のProviderによる同名2値の並列追加、重複抑止、片方だけの削除、既存レコード・TTLの保持、POST・DELETE適用後の503と再実行を確認 |
| 入力・エラー処理 | 不正入力、不完全応答、タイムアウト、リダイレクト拒否、エラーと設定への解決済みキーの混入防止を確認 |
| 静的検査・依存関係 | go vet、go mod verify成功 |
| xcaddy・設定読込 | ビルドとモジュール登録、staging・本番のvalidate成功。変換後の発行元は指定のLet's Encrypt 1件、DNSはxserverdomain |
| Docker | Compose構文とビルド成功。ネットワーク無効の一時コンテナで設定読込成功 |
| 実API・DNS-01 | 成功。TTL 60秒のTXTを1件追加し、発行後に自動削除。既存10件はTTL・IDを含め発行前後で完全一致 |
| Let's Encrypt staging | 成功。ループバック専用ポートで配信し、ワイルドカードSAN、staging発行者、有効期間を確認 |
| 保存と再起動 | 成功。同じ保存先で再起動後、再発行なしで同一シリアルの証明書を配信。DNSも一致 |
| 実DNSでの同名複数値の並列更新 | 未実施。模擬APIで確認 |
| 本番発行・更新時期の自動更新 | 未実施 |

macOSの既定SDKとリンカが非互換だったため、race検査時にSDKROOTでmacOS 26.5 SDKを指定した。

実証はxcaddyでビルドしたバイナリを使い、専用の保存領域とループバックアドレスで実施した。認証途中に権威DNS間でTXT応答の差があった。サンプルの反映待ち2分・タイムアウト10分で発行できたが、必要な時間は環境に依存する。
