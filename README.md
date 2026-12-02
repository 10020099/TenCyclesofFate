# 《浮生十梦》

《浮生十梦》是一款由大型语言模型驱动的沉浸式文字冒险游戏。玩家在每一世的选择、天命判定与“破碎虚空”的取舍，共同决定故事走向。

> 项目从 `CassiopeiaCode/TenCyclesofFate` 本地化重构而来。Go 是当前默认后端；旧 Python 后端保留在 `backend/app/` 作为迁移对照。Docker 镜像同样运行 Go 后端。

## 当前架构

- **Go 后端**：标准库 HTTP/JSON、Gorilla WebSocket、SQLite（纯 Go 驱动）。页面、提示词均嵌入可执行文件。
- **前端**：沿用原生 HTML/CSS/JavaScript；通过 `/api`、WebSocket 和 gzip JSON full-state 消息通信。
- **状态存储**：`game_data/game.db`。服务端按玩家 ID 串行处理状态变更，存档以 SQLite upsert 持久化。
- **AI**：调用 OpenAI Chat Completions 兼容接口，支持剧情、反作弊检查和可选图片生成。

## 本地运行（Go）

要求 Go 1.23 或更新版本，并配置兼容 OpenAI Chat Completions 的服务。

1. 在 `backend/.env` 中设置模型参数（也可通过环境变量设置）：

   ```dotenv
   OPENAI_API_KEY="your_api_key"
   OPENAI_BASE_URL="https://api.openai.com/v1"
   OPENAI_MODEL="ZhipuAI/GLM-5.3-Flash"
   OPENAI_MODEL_CHEAT_CHECK="ZhipuAI/GLM-5.3-Flash"
   HOST="127.0.0.1"
   PORT="8000"
   # 可选：IMAGE_GEN_MODEL、IMAGE_GEN_BASE_URL、IMAGE_GEN_API_KEY
   ```

2. 启动：

   ```sh
   go run .
   # 或
   ./run.sh
   ```

3. 浏览器打开 `http://127.0.0.1:8000`。新玩家点击“创建新身份”，先保存只展示一次的恢复密钥，再进入游戏。已有玩家粘贴恢复密钥继续登录。密钥由服务端使用安全随机源生成；数据库只保存 SHA-256 摘要，Cookie 为 HttpOnly。

恢复密钥是 bearer credential：能拿到密钥的人就能登录对应存档，请勿公开或提交到仓库。若旧 Python 版 `game_data/sessions/` 或根目录 `game_data.json` 存在，Go 后端启动时会尝试导入并保留原文件；导入的老玩家仍可用原密钥登录。新版本存档写入 `game_data/game.db`。

### Docker

```sh
docker pull ghcr.io/10020099/tencyclesoffate:latest
docker run --detach --name ten-cycles-of-fate \\
  --publish 8000:8000 \\
  --mount type=volume,src=ten-cycles-data,dst=/app/game_data \\
  --env OPENAI_API_KEY="your_api_key" \\
  ghcr.io/10020099/tencyclesoffate:latest
```

存档保存在 `ten-cycles-data` 卷中。可按需设置 `OPENAI_BASE_URL`、`OPENAI_MODEL`、`OPENAI_MODEL_CHEAT_CHECK` 及可选的图片生成环境变量。容器监听 `8000` 端口。

## 游戏行为

- 已有存档会继续保留并恢复；不会因为跨日登录自动清空。玩家可以自行决定何时继续游戏。
- Go 版本不执行 Python 脚本。`backend/app/` 下的旧实现暂时保留以便核对提示词及迁移行为。

## 开发验证

```sh
go test ./...
go test -race ./...
go vet ./...
node --test scripts/*.test.cjs
```

当前测试覆盖身份创建与恢复、存档续用、gzip WebSocket 多连接、状态更新保护、AI JSON 解析、mock AI 驱动的开局/掷骰/结算，以及嵌入式页面。

## 边界处理

- 角色表单单次保存支持最多 2 MiB；超限会提示，已填写的内容保留供调整。一般行动仍有独立长度限制。
- 模型处理期间的重复行动立即拒绝，不隐式排队执行；刷新可读取已保存的进行中状态。
- Cookie 失效后仍可创建新身份；注册、登录、登出、初始化统一校验请求来源。
- AI 仅对暂时错误（408、429、5xx）及网络错误重试，401/403 等永久错误立即返回。
- 中文长度粗估与 UTF-8 截断保持一致；图片接口在玩家状态锁外等待，过期图片不会覆盖新进度。
- 结算后保留既有进度，不承诺跨日自动重置。

## 来源与许可

项目基于原项目进行修改，仅供个人学习和娱乐用途。原项目地址：[CassiopeiaCode/TenCyclesofFate](https://github.com/CassiopeiaCode/TenCyclesofFate)。
