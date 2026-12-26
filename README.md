# EK-RA8P1 カメラエミュレーター

ユキミルのローカル開発用カメラ入力です。合成映像や手元の録画をフレーム単位で再生し、屋根の射影補正と3×3区画の雪被覆率を確認できます。Piが受信した実機のフレームも同じAPIに流せます。基板への書き込みと実際の映像転送は現地で検証します。

- [Piによる映像取得と公式FSPサンプルの準備](docs/pi-camera-capture.md)
- [評価キットの機能とエミュレーターの再現範囲](docs/ek-ra8p1-coverage.md)

## 起動

Python 3.13 と uv を使用します。

```sh
uv sync --locked
uv run --locked ek-ra8p1-emulator
```

Docker Compose でも同じ合成映像を起動できます。ホストへの公開先は `127.0.0.1:8781` です。

```sh
docker compose up --build --wait
```

`yukimiru-web-front` で通常の開発準備を済ませ、次の設定で起動します。

```sh
NEXT_PUBLIC_EK_RA8P1_URL=http://127.0.0.1:8781 npm run dev
```

[ユキミルの概要画面](http://127.0.0.1:3000/)の「デモ・再生」にある「カーポートの積雪プレビュー」で、フレーム、観測時刻、区画の雪被覆率と有効画素率を確認できます。フロントを別ポートで起動するときは、エミュレーターの `--origin` も変更してください。

## 録画で試す

ローカルに FFmpeg と ffprobe をインストールし、MP4、MOV、MKV、WebM形式のファイルを用意します。頭出しは1秒ごとで、観測時刻は指定した開始時刻に取得フレームの表示時刻を加算します。最大1時間の録画に対応します。動画が回転情報を持つ場合は、再生時の向きを基準に座標を指定します。

```sh
uv run --locked ek-ra8p1-emulator \
  --video recordings/carport.mp4 --roi recordings/roi.json \
  --device-id roof-01 --capture-start 2026-12-26T06:00:00Z
```

`roi.json` の例です。画像左上が `(0, 0)`、右下が `(1, 1)` です。四隅は住宅側左、住宅側右、道路側右、道路側左の順に指定します。`excluded_cells` は遮蔽などで観測できない区画の `[行, 列]` を1始まりで指定します。

```json
{
  "version": "local-carport-v1",
  "corners": [[0.25, 0.27], [0.75, 0.27], [0.91, 0.83], [0.09, 0.83]],
  "excluded_cells": [[3, 3]]
}
```

録画と合成映像はいずれも再生データとして扱い、画面には入力種別を表示します。雪被覆率は明るく色差の小さい画素が有効画素に占める割合です。有効画素が半分未満の区画は不明と表示します。反射や明るい屋根材も雪と判定されうるため、閾値の性能は実データでの検証が必要です。録画と校正ファイルはGit管理外の `recordings/` に置きます。

## Raspberry Pi エミュレーターの計測と照合

1. [ユキミルのローカル実演手順](https://github.com/dcon2027-yukidaruma/yukimiru-web-sv/blob/main/docs/demo.md)に沿ってAPIを起動し、`rpi-emulator capture` で保存したJSONを `./scripts/demo.sh replay <ファイル>` で送信します。
2. 同期した合成映像を試す場合は、そのJSONの `recorded_at` をカメラ側の `--capture-start` に指定します。既定の機器IDは双方とも `roof-01` です。録画では実際の撮影開始時刻を指定します。
3. Webの「デモ・再生」で「再生データ」を選びます。カメラフレームと最新のPi計測が同一機器・同じデータ種別で、観測時刻差が60秒以内かつPi計測が新鮮な場合に、照合済みの時刻差が表示されます。

## ローカルAPIとCI

- `GET /healthz` で起動状態、`GET /api/v1/preview?frame=0`（最新は `frame=latest`）で観測時刻、機器ID、入力種別、モデル・校正版、3×3区画、枠を描いたプレビューPNG（Base64）を取得します。
- このAPIはWebのローカル開発用です。運用の観測保存契約は別途合意が必要です。エミュレーターはPiやWebのAPIに画像を送信しません。
- PRとmainでRuffの整形・lint、分岐を含む80%以上のPythonカバレッジ、wheelの作成とインストール済みCLIのHTTP結合テスト、Composeの起動を検証します。mainの成功時にテスト済みwheelをGitHub Releasesに配布します。

```sh
uv run --locked ruff format --check .
uv run --locked ruff check .
uv run --locked pytest --cov --cov-report=term-missing
uv build --wheel --no-sources
```
