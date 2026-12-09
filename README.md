# mnemonic-scanner

批量扫描图片，识别其中的 BIP39 英文助记词（12/15/18/21/24 词，含校验和验证），命中后把**图片文件名 + 完整助记词**推送到 Telegram 机器人。

支持苹果原生 HEIC/HEIF（含 Live Photo 主帧），也兼容 jpg / png / webp / bmp / tiff。增量扫描：已处理过的文件不会重扫，改动过的文件会自动重扫。

---

## 工作原理

```
目录递归遍历
   └─ 扩展名过滤（.heic/.heif/.jpg/...）
        └─ HEIC → 临时 JPEG（heif-convert）
             └─ OCR 三轮（tesseract psm 6/4/11 + 二值化放大变体）
                  └─ 归一化 → 12/15/18/21/24 词滑窗
                       └─ BIP39 英文词表过滤
                            └─ BIP39 checksum 校验  ← 误报在这里被干掉
                                 └─ Telegram 推送（文件名 + 完整词组）
```

关键设计：

- **checksum 校验**是核心。OCR 噪声很容易凑出一串看起来像助记词的英文单词，只有真的通过 BIP39 校验和的才会被推送。
- **三轮 OCR**：整块文本、列文本、稀疏文本，外加一次灰度二值化 + 2 倍放大的变体。单轮漏掉的在另一轮补回来。
- **通道隔离**：三轮 OCR 结果用哨兵行分隔后分别匹配，避免一条词组跨越两次识别的接缝被拼成假命中。
- **最长优先**：24 词的词组内含的 21 词滑窗可能碰巧通过校验，只报最长的那个。
- **增量状态**：`state.json` 记录每个文件的 `mtime + size` 指纹，轮询时先 stat 一遍就能跳过全部已处理文件。

## 快速开始（Docker）

```bash
git clone https://github.com/rreinger0328/ggggggg.git
cd ggggggg/deploy
cp .env.example .env
vi .env                      # 填 TG_BOT_TOKEN / TG_CHAT_ID / PIC_DIR

docker compose up -d         # 有镜像就拉，没有就本地构建
docker compose logs -f
```

`docker-compose.yml` 同时写了 `image` 和 `build`，所以 **不依赖 GHCR 也能跑**：

| 命令 | 行为 |
|---|---|
| `docker compose up -d` | 先尝试拉镜像，失败则从源码构建 |
| `docker compose up -d --build` | 强制本地构建（改了代码就用这个） |
| `docker compose pull` | 强制拉取已发布镜像 |

镜像私有，想拉的话先登录：

```bash
./deploy/login.sh
```

脚本会要求一个带 `read:packages` 权限的 Personal Access Token，输入时不回显，也不会进 shell history。

容器每 `SCAN_INTERVAL`（默认 5m）扫一遍 `PIC_DIR` 的新图片。`PIC_DIR` 以只读方式挂载。

## 快速开始（裸机）

```bash
# 依赖
sudo apt update
sudo apt install -y libheif-examples tesseract-ocr tesseract-ocr-eng

# 构建
go build -o scanner .

# 先试跑，不推送，只看命中
./scanner -dir /path/to/pics -dry-run -once

# 正式运行
export TG_BOT_TOKEN=123456:ABC...
export TG_CHAT_ID=123456789
./scanner -dir /path/to/pics -interval 5m -concurrency 4
```

## 配置

命令行 flag 优先，其次环境变量。

| flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `-dir` | `SCAN_DIR` | `/pics` | 扫描根目录，递归 |
| `-interval` | `SCAN_INTERVAL` | `5m` | 轮询间隔（Go duration：`30s`/`5m`/`1h`） |
| `-concurrency` | `SCAN_CONCURRENCY` | `4` | 并发 OCR worker 数 |
| `-token` | `TG_BOT_TOKEN` | — | Telegram bot token |
| `-chat` | `TG_CHAT_ID` | — | Telegram chat id |
| `-state` | `STATE_PATH` | `/state/state.json` | 增量状态文件 |
| `-once` | — | false | 扫一轮就退出（配 cron 用） |
| `-dry-run` | `SCAN_DRY_RUN` | false | 只打日志不推送，不需要 token |

## 推送格式

```
助记词命中
文件: IMG_2043.HEIC
路径: /pics/2026/01/IMG_2043.HEIC
词数: 12
词组: abandon ability able about above absent absorb abstract absurd abuse access accident
```

纯文本发送，不开 parse_mode —— 文件名里一个 `_` 就足以让 HTML 模式整条消息 400。

## 获取 Telegram 参数

1. 找 [@BotFather](https://t.me/BotFather) 发 `/newbot`，拿到 `TG_BOT_TOKEN`。
2. 给 bot 发一条任意消息（必须先发，否则 chat 不存在）。
3. 访问 `https://api.telegram.org/bot<TOKEN>/getUpdates`，取 `result[0].message.chat.id` 作为 `TG_CHAT_ID`。

## 注意

- **只认 BIP39 官方英文 2048 词表**。中文助记词、Electrum 词表、SLIP-39 都不匹配。
- **HEIC 多帧**（Live Photo）默认只取主帧。
- **10-bit / HLG 照片**可能 `heif-convert` 解码失败，会记错误日志并跳过，下轮重试。
- **OCR 失败不标记完成**：临时故障的文件下一轮会重新尝试。
- **Telegram 限流**：全局 1 条/秒，429 按服务端 `retry_after` 退避，5xx 重试 3 次。
- 扫描目录挂载为只读，程序不写入被扫描的目录。

## CI

`.github/workflows/docker.yml`：每次 push 到任意分支跑 `go vet` + `go test`，通过后构建 `linux/amd64` 和 `linux/arm64` 双架构镜像。推送到默认分支时发布到 GHCR：

```
ghcr.io/rreinger0328/ggggggg:latest
ghcr.io/rreinger0328/ggggggg:sha-<short>
```

构建完成后 workflow 会拉回镜像做一次 smoke test，确认 `heif-convert` 和 `tesseract` 都在 PATH 上、`scanner -h` 能跑，否则整个 job 失败。

PR 只构建不推送。首次推送后镜像默认私有，服务器拉取需要 `docker login ghcr.io`，或去仓库 Settings → Packages 把镜像设为 public。

## 开发

```bash
go vet ./...
go test ./...
```

测试里用伪造的 `tesseract` / `heif-convert` 可执行文件驱动完整流水线，不需要真的装 OCR 后端。
