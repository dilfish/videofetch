# AGENTS.md

videofetch 是单二进制 Go 工具：抓取页面里暴露的媒体流（HLS / 直链 / 图片）并下载，`-serve` 时还是一个本地视频管理服务。`proxywrapper/` 是同仓库的配套代理启动器（子包），共用同一个 module。

## 提交前必须过的检查

都在仓库根目录跑；任何一步不通过都不要提交。

1. 格式：`gofmt -l .` 必须无输出（否则 `gofmt -w <file>`）。
2. 静态检查，三条都要 0 告警：

   ```
   go vet ./...
   staticcheck ./...
   golangci-lint run --tests=false --default=none -E errcheck,staticcheck,govet --timeout 3m ./...
   ```

   加 `--tests=false` 是刻意的：测试里忽略 `httptest` handler 的 `w.Write` / `fmt.Fprint` 返回值是允许的，生产代码不允许。

3. 测试（含竞态检测）：`go test -p 1 -count=1 -race -timeout 180s ./...`
   `-p 1` 是必须的，不是保险丝：本机并行跑两个包时，`proxywrapper` 的测试在不停地 `exec`（`tar`、`sing-box`），会偶发把 `videofetch` 里执行 ffmpeg shim 的 `exec.Command` 卡在 `wait4` 上等超时（本机实测 5 次挂 2 次，加 `-p 1` 后 10 次全过）。看到 `exec.Command`/`syscall.wait4` 卡住先怀疑这个，不要顺藤摸瓜改业务代码。
4. 工作区干净度：`git status --short --untracked-files=all` 只应出现本次要提交的文件。构建产物（`/videofetch`、`proxywrapper/proxywrapper`、`proxywrapper/sing-box-*`、`*.mp4` / `*.ts` / `*.m3u8`）已在 `.gitignore` 里，不该出现。

## 错误处理约定

- 不静默丢错误。确实要忽略时显式写 `_ = f()`，并在同一行注释说明为什么可以忽略（只读文件的 `Close`、best-effort 清理、响应已发出无法补救的 `Write`）。
- 包装错误一律用 `%w` 保留原因，并补上能定位的上下文（URL / 路径 / 步骤名），例如 `fmt.Errorf("fetch segment %d: %w", i+1, err)`。
- 写返回值必须检查：`Write` 返回 `n < len(p)` 要报 `io.ErrShortWrite`（见 `direct.go` 的 `copyProgress`）。
- 所有网络请求走 `Client.do()`（或 `Get` / `getBytesFinal`）：它统一挂 Referer/UA、响应体空闲超时和读上限。直接 `c.http.Do` 会绕过这些保护。
- 批量下载要能提前退出：用 `context` 版本（`Client.GetBytesContext`），第一个分片失败就 `cancel()`，别让剩下的分片白下载（见 `hls.go` 的 `fetchPlaylistTo`）。
- 响应体一律用 `readAllLimited` 读，不要裸 `io.ReadAll`，否则恶意 CDN 能让进程无限占内存。

## 注释必须与实现一致

文档比代码更容易说谎。改行为时同步改注释和 `help.go` / `README.md` 里的参数说明（`-timeout` 同时是响应头超时和响应体空闲读超时）。`hls.go` 里「峰值磁盘≈一份流」曾经和「先全部下完再拼接」的实现不符，就是这类事故。

## 测试约定

- 用 `httptest` 起本地服务，测试不依赖外网。
- 需要 ffmpeg 的路径用 shim 脚本替换 `PATH`（见 `gaps_test.go` 的 `TestHaveFFmpegAndRemux`），不要依赖宿主机真的装了 ffmpeg 或其他 PATH 上碰巧存在的二进制。
- 超时相关断言用毫秒级时长，并且要在 `-race` 下稳定；并发取消类断言优先检查「第二个请求从来没发出去」，而不是只看耗时。

## 提交信息

格式是 `scope: 小写祈使句描述`，scope 用出问题的组件（`client`、`hls`、`direct`、`server`、`gitignore`、`proxywrapper` …）。空一行后写正文：为什么这么改、改之前是什么问题、影响范围。不要罗列 diff。
