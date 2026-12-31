# PiによるEK-RA8P1映像取得

## 構成

EK-RA8P1 v1の付属OV5640 → MIPI CSI-2/VIN → SDRAM → J10のJ-Link仮想COM → PiでPNG保存 → 開発PCの `/api/v1/preview` → ローカルHTTPクライアント。

[公式MIPI CSIサンプル](https://github.com/renesas/ra-fsp-examples/tree/52637d95ff4f4011b2708ad3d2b10ef5449a48ac/example_projects/ek_ra8p1/mipi_csi/mipi_csi_ek_ra8p1_ep)はVINで変換したRGB565を画面とデバッガーに出します。こちらではフレーム完了時にコピーし、サンプルが使用するSCI8のVCOMでPiへ送ります。J10のシリアル配線は[v1マニュアルのDebug Serial](https://www.renesas.com/en/document/mat/ek-ra8p1-v1-users-manual#page=28)に記載されています。専用ファームウェアの転送は115200 bps、8N1、フロー制御なしで、256×150画素の1フレームに理論上約6.7秒かかります。固定カメラの間欠観測用です。

## 電源を入れずにできる準備

[Renesas RA FSP 6.7.0](https://github.com/renesas/fsp/releases/tag/v6.7.0)、e² studio 2026-10.1、LLVM Embedded Toolchain for Arm 22.1.0を使用します。公式リポジトリから対象サンプルだけを取得し、元のツリーと分離したプロジェクトを生成します。

```sh
git clone --filter=blob:none --sparse https://github.com/renesas/ra-fsp-examples.git
git -C ra-fsp-examples checkout --detach 52637d95ff4f4011b2708ad3d2b10ef5449a48ac
git -C ra-fsp-examples sparse-checkout set example_projects/ek_ra8p1/mipi_csi
mkdir -p recordings
go run ./cmd/ek-ra8p1-prepare-fsp ra-fsp-examples recordings/ek-ra8p1-firmware
```

e² studioに生成先を既存プロジェクトとしてインポートし、FSPで **Generate Project Content** を実行してBuildします。VS CodeのRenesas拡張を使う場合は `go run ./cmd/ek-ra8p1-prepare-fsp --cmake` に続けて入力・出力先 を指定し、同じFSPで再生成してからCMakeでビルドします。スクリプトは既存プロジェクトを上書きせず、上流のサンプルバイナリもコピーしません。

ヘッドレスでCMakeビルドする場合は、`--cmake` で準備したプロジェクトに対して次を実行します。 `ARM_LLVM_TOOLCHAIN_PATH` にはLLVM 22.1.0の `bin` を指定します。成功すると `build/mipi_csi_ek_ra8p1_ep_cmakebuild.hex` が生成されます。

```sh
cd recordings/ek-ra8p1-firmware
rasc --generate --devicefamily ra --compiler LLVMARM \
  --toolchainversion 22.1.0 --buildconfiguration Debug "$PWD/configuration.xml"
cmake -S . -B build -G Ninja -DCMAKE_TOOLCHAIN_FILE=cmake/llvm.cmake \
  -DCMAKE_BUILD_TYPE=Debug -DIDE_SUPPORTS_PRE_POST_BUILD_ACTIONS=ON
cmake --build build
```

ファームウェアはVIN出力の中心画素を4画素間隔で取り出し、DMAの書き込みが完了したバッファをコピーします。この専用ビルドのD-cacheは無効にします。PiはASCIIで `F` + 8桁の16進要求ID + LF を送り、応答を待ちます。応答は `RA8F`、同じ要求ID、幅・高さ（16ビットLittle Endian）、画素のCRC-32（32ビットLittle Endian）、RGB565 Little Endian画素の順です。IDが異なる応答やCRCが一致しないフレームは保存対象外です。

結合テストは `go test -run ^TestIntegrationFirmwareFrame ./internal/...` です。Cのフレーム送信コードが組み立てたデータを受信処理へ流し、保存後のHTTP応答を確認します。試験画像は合成です。

## 実機から取得する

PiにGo 1.25以降を用意し、J-Linkのシリアルデバイスを `/dev/serial/by-id/` で確認します。ログに記録する時刻は、要求に一致したフレームヘッダーをPiが受信したときのUTCです。

```sh
mkdir -m 700 -p captures
go run ./cmd/ek-ra8p1-capture \
  --port /dev/serial/by-id/<J-Linkのデバイス> \
  --device-id carport-01 --source measured --count 10 \
  --output captures/carport-session-01
```

PNGに `observed_at`、`device_id`、`source`、`session_id`、`capture_id` を埋め込み、書き込みが完了してからファイル名を確定します。取得コマンドの既定は `simulation` です。実機フレームと確認できた現地測定で `--source measured` を指定します。受信失敗時はそれまでの完全なPNGを保持します。

Pi上で校正JSONを用意してAPIを起動すると、SSHローカル転送で開発PCのプレビューに表示できます。カメラAPIの待ち受けはPiのループバックのままです。取得コマンドがセッションディレクトリを作成してから、別の端末で起動します。

```sh
# Pi
go run ./cmd/ek-ra8p1-emulator \
  --captures captures/carport-session-01 --roi recordings/roi.json

# 開発PC Piのホスト名に置き換える
ssh -N -L 127.0.0.1:8781:127.0.0.1:8781 pi-host
```

保存済みセッションをPiなしで再生する場合は、開発PCに同期して開きます。同期先と機器固有の校正JSONはGit管理外に置きます。

```sh
umask 077
mkdir -p captures
rsync -rt --delay-updates pi-host:~/ek-ra8p1-emulator/captures/carport-session-01/ \
  captures/carport-session-01/
go run ./cmd/ek-ra8p1-emulator \
  --captures captures/carport-session-01 --roi recordings/roi.json
```

`GET /api/v1/preview?frame=latest` で、セッションに到着した最新画像とメタデータを取得できます。
