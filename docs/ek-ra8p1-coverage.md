# EK-RA8P1 v1の機能と再現範囲

このリポジトリのローカル開発対象は、ユキミルが受け取る映像と観測メタデータです。実機ファームウェアの取込経路と、ホスト側で再現する範囲を表にまとめます。基板の構成は[評価キット製品ページ](https://www.renesas.com/ja/design-resources/boards-kits/ek-ra8p1)と[v1ユーザーズマニュアル](https://www.renesas.com/ja/document/mat/ek-ra8p1-v1-users-manual)、マイコンの能力は[RA8P1製品ページ](https://www.renesas.com/ja/products/ra8p1)に基づきます。

| 機能 | 評価キット・公式サンプルの範囲 | このリポジトリの対応 |
| --- | --- | --- |
| カメラ画像入力 | 付属OV5640、MIPI CSI-2 + VIN、パラレルDVP + CEU。公式MIPI CSIサンプルはSDRAMにRGB565を格納 | 合成画像、録画、Piが保存した実機フレームを同じAPIで再生。CSI-2のパケット、I²Cレジスタ、VIN/CEU、露出・画質の物理モデルは未実装 |
| 映像のUSB転送 | J10はJ-LinkのVCOMとデバッグ。キット本体には別途USB HS/FSホスト・デバイスポート。公式USBX_huvcは外付けUSBカメラを受けるホスト例 | 専用ファームウェアでJ10のVCOMへRGB565を転送する構成。ホストの疑似端末で送受信を検証。USB列挙・UVC周辺機器・実シリアルのタイミングは未実装 |
| LCD・タッチ | 付属7型パラレルRGB 1024×600タッチLCD、MIPI DSI拡張端子、GLCDC、2D描画 | Webの映像枠と区画表示を実装。LCD信号、タッチ入力、GLCDC、2Dアクセラレータ、MIPI DSIは未実装 |
| CPU・AI | Cortex-M85 1 GHz、Cortex-M33 250 MHz、Ethos-U55、内蔵メモリ、TrustZone。公式Vision AIサンプルに画像分類や顔検出 | ホスト上の明度・色差による被覆率の基準手法。命令実行、ファームウェア起動、NPU推論、メモリマップ、セキュリティ機能は未実装 |
| オーディオ | PDM MEMSマイク、DA7212コーデック、スピーカー出力 | 録画の音声は処理対象外。マイク、コーデック、I²S/SSI、音声認識は未実装 |
| 有線通信と拡張 | RJ45ギガビットEthernet、USB HS/FS、Pmod、Arduino Uno R3形状、Grove/Qwiic等の未実装フットプリント。MCUにCAN FD、I²C/I3C/SPI/UART、ADC/DAC | ホストOSのTCP/HTTPとUSBシリアルだけを利用。ボードのEthernet/TSN、CAN、拡張端子、GPIO、アナログ入出力のモデルは未実装 |
| メモリ・デバッグ・操作 | 基板上に64 MB Octo-SPIフラッシュ、64 MB SDRAM、J-Link/SWD/JTAG、LED、ボタン、ジャンパ、電流測定。MCUにRTCとタイマー | ホストの記録ファイルとUTCを利用。外部メモリ、クロック/タイマー、デバッグ、電源・消費電流、LED/スイッチのモデルは未実装 |

付属カメラのMIPI CSI-2と付属パラレルLCDは公式カメラデモで併用できます。v1基板のMIPI CSIとMIPI DSIはPHYを共有します。DVPモードもパラレルLCDなどとのピン共有があるため、他の構成を試すときは基板マニュアルの設定を確認します。[Vision AIアプリケーションノート](https://www.renesas.com/ja/document/apn/building-vision-ai-application-using-ra8p1-mcu-ethos-u55-npu#page=7) · [MIPI CSIサンプル](https://github.com/renesas/ra-fsp-examples/tree/52637d95ff4f4011b2708ad3d2b10ef5449a48ac/example_projects/ek_ra8p1/mipi_csi/mipi_csi_ek_ra8p1_ep) · [USBXホストUVCサンプル](https://github.com/renesas/ra-fsp-examples/tree/52637d95ff4f4011b2708ad3d2b10ef5449a48ac/example_projects/ek_ra8p1/USBX_huvc)

## Pythonを使う理由

[rpi-emulator](https://github.com/dcon2027-yukidaruma/rpi-emulator)のPythonコードは、実機側の[yukimiru-client](https://github.com/dcon2027-yukidaruma/yukimiru-client)から同じセンサーのピン定義・Reader・応答デコードを再利用します。Raspberry Pi 4を起動する部分はQEMUです。Pi OS上での試験では、実機用Python CLIをゲストOSから実行します。

EK-RA8P1側では、ホスト側の画像処理にPillow、録画デコードにFFmpeg、Piのシリアル受信にpyserialを利用します。画像と時刻を同じHTTPレスポンスにでき、既存のユキミルWebと結合テストを組みやすいためPythonを使っています。評価キットで動くVIN・UART連携およびフレーム送信ファームウェアはRenesas FSP上のCです。
