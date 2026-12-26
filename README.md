# videofetch

通用网页视频抓取工具：输入一个网页 URL，自动分析页面里的播放器配置，提取视频流地址并下载。

支持：

- 直链视频（.mp4 / .webm / .flv 等）直接下载，支持断点续传
- HLS（.m3u8）分段流下载：自动解析 master 多码率列表、AES-128 解密、并发下载分片；支持 MPEG-TS（.ts）和 fMP4（`EXT-X-MAP` init 段 + 碎片）两种分片格式
- 常见播放器配置提取：`<video>/<source>` 标签、`og:video` meta、JSON-LD `VideoObject`、DPlayer 类 `data-config`（自动识别 h264/h265 双路流）、同域 iframe 播放页（跟进 2 层）
- JS 写入的 percent 编码 source 解码：`document.write(strencode2("%3C…"))` 这类页面（91porn 等）解码出真实播放地址，标签 `strencode`；HTML 注释里的占位/废弃媒体 URL 不再被 raw 扫描误收
- HTTP / SOCKS5 代理（socks5h 由代理端解析 DNS，避免本地 DNS 污染）
- 自定义 Referer / User-Agent（防盗链）
- 系统有 ffmpeg 时自动把 HLS 原始容器转封装为 mp4，否则保留拼接后的 MPEG-TS 或 fragmented MP4
- `-list` 展示每条流的时长 / 分片数 / 分辨率 / 文件大小，便于区分正片与广告、预览等短内容

## proxywrapper（订阅代理启动器）

订阅 → 本地 socks5 的独立工具。videofetch 自身不解析订阅、不实现代理协议——需要代理时，用这个同仓库的配套工具把代理拉起来，再把地址交给 videofetch 的 `-proxy`：

```sh
go build -o proxywrapper/proxywrapper ./proxywrapper
go build -o ./videofetch .

# 列出订阅里的节点（自动解析 base64/明文分享链接，跳过无效占位）
./proxywrapper/proxywrapper -list -sub <订阅URL>

# 选节点、下载 sing-box 核心（首次 -bootstrap）、起本地 socks5、健康检查
./proxywrapper/proxywrapper -sub <订阅URL> -pick 5 -port 7891 -bootstrap
#   → ./videofetch -proxy socks5://127.0.0.1:7891 ...

./proxywrapper/proxywrapper -stop        # 按 state.json 停掉核心
./proxywrapper/proxywrapper -status      # 当前运行状态 + 健康检查 + 出口 IP 归属地
```

一条链跑完（起代理 + 走代理下载）：

```sh
./proxywrapper/proxywrapper -sub <订阅URL> -pick 5 -port 7891 -bootstrap && ./videofetch -proxy socks5://127.0.0.1:7891 -url <页面URL> -list
```

- 支持协议：vless（含 vision flow/tls/ws）、trojan、shadowsocks、vmess（tcp/ws）；不支持的分片传输类型会跳过该节点
- 核心是 sing-box（官方 release 自动下载，或 `-core` 指定已有二进制）；`-pass user:pass` 给本地 socks5 加认证
- 状态存 `~/.proxywrapper/state.json`，核心日志在 `~/.proxywrapper/core-*.log`；重新启动会自动先停掉上一个

## 安装

```sh
cd videofetch
go build -o ./videofetch .
```

以下示例默认使用仓库根目录中刚构建的 `./videofetch`。macOS 和 Linux 是主要支持平台；Windows 是二级支持平台，目前不纳入 CI 保证，`proxywrapper` 仍依赖 Unix 进程接口。

## 用法

```sh
# 列出页面里发现的所有视频流（类型 / 来源 / 时长 / 分片数 / 大小）
# 行号从 1 开始，一个播放器一行；同一播放器有 h264 + h265 两路时只显示 h265（体积更小）
./videofetch -url <页面URL> -list

# 下载全部（-list 显示的所有流，每播放器一路，默认 h265 变体；输出到当前目录，随机命名）
./videofetch -url <页面URL>

# 只下载第 1 和第 3 行（对应 -list 的行号，1-based）
./videofetch -url <页面URL> -pick 1,3

# 下载第 1 到第 4 行（范围写法）
./videofetch -url <页面URL> -pick 1-4

# 指定代理（被墙站点必须用 socks5h 让代理端解析 DNS）
./videofetch -url <页面URL> -proxy socks5://localhost:1140

# 防盗链：指定 Referer 与 UA
./videofetch -url <页面URL> -referer https://example.com/ -ua "Mozilla/5.0 ..."

# -pick 选的是播放器，-quality 选编码：明确要所选播放器的 h264 变体
./videofetch -url <页面URL> -pick 1,3 -quality h264

# 站点解锁：页面初始抓不到流时走站点解锁流程
# （支持 lurl.cc / lurlcdn.cc / myppt.cc 的同一套密码门、drrop.cc 密码视频、
#   liurl.cc 的 LiURL 密码门、twgo.cc / twgocdn.cc 的 TWGO 密码门、load.tw 年龄+密码门、urlo.cc 年龄门）
./videofetch -url https://lurl.cc/h3Uvq -list -ex -pass 1113
./videofetch -url https://lurlcdn.cc/d/AbCdE -list -ex -pass 1113
./videofetch -url https://myppt.cc/s/AbCdE -list -ex -pass 1113
./videofetch -url https://drrop.cc/v/0728148421 -list -ex -pass 6666
./videofetch -url https://liurl.cc/jBC52P -list -ex -pass 1211
./videofetch -url https://twgo.cc/iwCDXS -list -ex -pass 1226
./videofetch -url https://urlo.cc/kQIFpKG -list -ex -images
./videofetch -url https://load.tw/kcz9IR -list -ex -pass 1219 -images

# mork.ro：签名链绑定浏览器会话，普通客户端直接 403；
# 自动走站点的 ?mf=1 渲染换 R2 预签名地址（无需 -ex/-pass）
./videofetch -url https://mork.ro/AbCdE -list

# 完整参数
./videofetch -url <页面URL> -proxy socks5://localhost:1140 -pick 1-4 -quality best -workers 8 -timeout 60
```

输出命名：每次运行生成一个 5 位随机小写字母前缀，文件名为 `<前缀>.<行号>.<扩展名>`（如 `abcde.1.mp4`、`abcde.3.mov`，行号对应 `-list` 的行号，一一对应）。直链和图片尽量保留 URL 中的扩展名（图片 `.jpeg` 归一为 `.jpg`），HLS 使用 `.mp4`，无法判断时也默认 `.mp4`。文件生成在当前目录。

参数说明：

| 参数 | 默认 | 说明 |
|------|------|------|
| `-url` | 必填 | 页面地址（也可作为第一个位置参数） |
| `-pick` | 全部 | 只下载指定行；不指定时下载 `-list` 显示的所有流。1-based，与 `-list` 行号一致；支持 `1,3`、`1-4`、`2,5-6` 混合 |
| `-proxy` | 无 | `http://host:port` 或 `socks5://host:port`（socks5h 同义） |
| `-referer` | 页面自身 origin | 防盗链 Referer |
| `-ua` | Chrome UA | User-Agent |
| `-list` | false | 只列出发现的流，不下载；HLS 显示时长/分片数/分辨率（需请求播放列表），直链显示文件大小 |
| `-quality` | best | `best`/`lowest`：master 列表按带宽挑；`h264`/`h265`：与 `-pick` 组合时决定所选播放器用哪路变体。默认优先 h265（同画质体积约小一半，兼容性略差），明确要 h264 时用 `-quality h264` |
| `-workers` | 8 | HLS 分片并发数 |
| `-timeout` | 60 | HTTP 响应头超时（秒）；同时作为响应体读取的空闲超时，超过该时长没有新数据会中止 |
| `-images` | false | 同时提取 `<img>` 图片附件：在 `-list` 里以 kind `image` 显示，按直链下载；懒加载属性（`data-src`/`ess-data`/`file` 等）优先于 `src`，同域图片（logo/头像/表情）自动跳过；`canvas_img('<url>')` 画到 `<canvas>` 的附件（lurl.cc 照片页）同样提取，记为 label `canvas` 且不做同域过滤；单张失败只跳过不中断。`-pick` 行号同样适用 |
| `-ex` | false | 常规提取不到流时尝试站点解锁流程（支持 lurl.cc / lurlcdn.cc / myppt.cc 同一套密码门：算 pp_a 反爬哈希 → POST session.php → 带 cookie 重抓页面；drrop.cc 密码视频：POST verify-password 换签名流地址，token 5 分钟有效；liurl.cc：POST /api/unlock/<code> 换带 token 的内容页再解析 /media/ 的 302 落地地址，token 1 小时有效；twgo.cc / twgocdn.cc 密码门：算 pp_a 反爬哈希 → POST /unlock.php 换带 k token 的 twgocdn.cc 查看页 → 抓页面取 <source> 直链；load.tw 年龄+密码门：先 POST _confirm_adult=1 过 18 岁确认，再 POST password 过密码门（同一 URL + _csrf + session cookie），只取内容页 media-stack 里的媒体；urlo.cc 年龄门：POST /api/age-gate 拿 urlo_age_ok/urlo_ad_seq cookie 后重抓内容页，媒体在 media.urlo.cc 裸链直下）。无锁页面自动退回普通提取，默认行为不变 |
| `-pass` | 无 | `-ex` 站点解锁用的密码；这套 ppt 系密码门对错误密码也可能回 SUCCESS，真实判据是解锁后页面有无媒体，拿不到会报 "wrong password?"；drrop 错误密码直接报 wrong_password；liurl 错误密码回 401 `密碼錯誤，請再試一次`；load.tw 错密码后页面仍停在密码表单，报 wrong password |

## 局域网视频服务

`-serve` 把当前目录的视频做成一个网页列表，浏览器/手机可以直接播放、删除。

```sh
# 默认监听所有网卡（:8080），启动后日志会打印局域网可用的地址
./videofetch -serve

# 指定端口和视频目录
./videofetch -serve -addr :9000 -dir ~/Downloads

# 只允许本机访问（不要暴露到局域网）
./videofetch -serve -addr 127.0.0.1:8080
```

启动日志里 `局域网访问: http://192.168.x.x:8080` 那几行就是给其他设备用的地址（优先列出私有网段 IPv4）。注意：能访问该地址的同网段设备也可以删除视频；公共 Wi-Fi 下建议用 `-addr 127.0.0.1:8080` 限制访问。如果局域网设备仍连不上，先检查 macOS 防火墙/本地网络权限是否放行 `videofetch`。

## 通用原理

1. **找真实媒体地址**：抓页面 HTML，从播放器配置里找出视频流。常见位置：`<video>/<source>`、`og:video` meta、JSON-LD `VideoObject`、DPlayer 等播放器的 `data-config` JSON、iframe 播放页。挖出来通常是两种：`.mp4` 直链，或 `.m3u8`（HLS）。
2. **直链**：直接 HTTP 下载，服务端支持 Range 时中途断线可续传。
3. **HLS**：解析 m3u8（含 `#EXT-X-STREAM-INF` 则是多码率 master，按带宽挑选一路）→ 并发下载 `.ts` 分片 → 按 `EXT-X-KEY` 的 key 和 IV 做 AES-128-CBC 解密（未指定 IV 时用分片序号）→ 按序拼接 → ffmpeg `-c copy` 转封装成 mp4。

常见问题：

- **auth_key 限时**：很多站点在页面/播放列表里动态签发带时效的签名 URL，过期后下载报 403，重新跑一次即可拿到新签名。
- **防盗链**：CDN 校验 Referer 时加 `-referer`。
- **被墙域名**：加 `-proxy socks5://...`，代理端解析 DNS 避免污染。
- **不支持的**：DRM（Widevine / FairPlay）、`SAMPLE-AES` 加密、`BYTERANGE` 分片（少见，遇到会明确报错而不是产出坏文件）。

## 站点解锁原理（lurl.cc / lurlcdn.cc / myppt.cc / drrop.cc / liurl.cc / twgo.cc / load.tw / urlo.cc）

这些站普通提取拿不到流，原因各不相同，`-ex` 里走的是各自专门流程（`lurl.go` / `drrop.go` / `liurl.go` / `twgo.go` / `loadtw.go` / `urlo.go`）：

**lurl.cc / lurlcdn.cc / myppt.cc —— 同一套页面密码门 + 反爬哈希**

- 同一家（ppt 系）的三个域名，模板一模一样，只是字段名和路径不同：
  - `lurl.cc/<id>`、`lurlcdn.cc/d/<id>`（**lurlcdn 只是别名入口，会 302 到 `lurl.cc/<id>`**，所以解锁 POST 必须跟着重定向到真正出表单的域名）、`myppt.cc/<id>` 与 `myppt.cc/s/<id>`（后者只是多一层前缀，302 回 `/<id>`）
  - 字段名：lurl 是干净名字（`GETdomin` / `encrypt_pass` / `password`），myppt 全混淆（`GETdpcha2omin` / `encrypt_pass_vokgj` / `pasahaicsword`），后缀每次部署/每次请求都可能变
  - myppt 的 `encrypt_pass_*` 输入框在 HTML 里是空的，token 由内联 JS `var encrypt_pass_xxx = "…"` 赋进去，必须去 JS 里取
  - myppt 还多一个诱饵文本框 `myppt_fuck`：浏览器序列化表单时提交空值，脚本直接抄字段名会漏掉它；检测因此按 placeholder（`輸入密碼`）/ 字段前缀（`GET*`、`encrypt_pass*`）来做，不写死名字（`parseLurlGate`）
- 页面 HTML 里本来就有 `<video><source>` 直链，但外层套了密码门：未解锁时服务器不渲染 source，只渲染一个密码表单
- 表单里除了密码还有 `pp_a` 字段：页面内联 JS 用一个 FNV-1a 变体哈希对随机的 `data-pp` 字符串现场计算（防脚本直提）；`videofetch` 在 Go 里复算同样的哈希（`computePpA`，`lurl_test.go` 里有用站点原始 JS 在 node 里验证过的向量）
- 两个坑：
  - **每个页面都带这段表单/JS 模板**（广告占位 `iyl-data='http://a.d/adblo_ck.jpg'` 也是模板的一部分），所以"页面里有 form_password/session.php 字样"不是密码门的证据；真门的特征是 `encrypt_pass*` 隐藏字段 + `data-pp` 同时存在（`parseLurlGate` 按此判断）；"页面无 `<source>`"由调用侧保证——只有常规提取不到流（`len(streams)==0`）才会进解锁流程，无锁页面自动退回普通提取
  - **服务端对错误密码也可能返回 SUCCESS**（`text` 是"輸入密碼"这类提示），真实判据是解锁后重抓的页面有没有媒体，没有就报 "wrong password?"
- `data-pp` 每次刷新都重新生成，pp_a 相关的测试向量只和其输入字符串配对才有意义
- 解锁成功后 session cookie 留在 client 的 cookie jar 里，重抓页面和媒体下载都带着它；同时把 Referer 改成**完整页面 URL**（myppt 的媒体 CDN `mpr*.myppt.cc` 拒绝对裸 origin 的请求，实测 403，浏览器也是发完整 URL）

**drrop.cc —— Next.js SPA，媒体地址只在解锁后的 JSON API 里**

- SSR 返回的 HTML 既没有视频地址也没有表单，密码解锁是纯客户端 JS 调 JSON API，任何页面正则都提不出来
- 流程：`POST /api/verify-password {code, password}` → 返回签名 token → `GET /api/stream/<code>?t=<token>`（`video/mp4`，支持 Range）
- token 特性：**5 分钟有效、不绑定 cookie**，所以解锁后直接走普通直链下载（含续传）；下载超过 5 分钟且需要重试时要重新走一次解锁
- 错误语义可靠：错密码明确返回 `wrong_password`（和 lurl 相反）
- 没带 `-pass` 时会明确报错提示补上，而不是产出空文件

**liurl.cc —— 另一家（LiURL），JSON 解锁 + token 签名，和 ppt 系无关**

- 域名长得像 lurl.cc 但完全是另一套站点，`isLiurlURL` 只认 `liurl.cc` 及其子域，不走 `parseLurlGate`
- 流程：`GET /<code>`（密码页，内联 JS `const CODE = "<code>"` / `REQUIRE_PASSWORD`）→ `POST /api/unlock/<code> {"password": …}` → `{"ok":true,"redirect_url":"/v/<code>?t=<token>"}` → 内容页 `<video src="/media/<code>?t=<token>">` → `GET /media/…` **302 到 Cloudflare R2 的 presigned 对象**（`.mov`/`.mp4`/`.jpeg`）
- **token 是唯一凭据**：不绑 cookie、不校验 Referer、1 小时有效；`/v/<code>` 没有有效 `t` 会 302 回密码页，`/media/` 过期回 403
- 错误语义可靠：错密码回 **401** `{"error":"密碼錯誤，請再試一次"}`，不存在 lurl 那种"SUCCESS 但空页面"的歧义
- `/media/` 的 302 在提取阶段就跟随一次拿到 R2 落地地址（`liurlResolveObject`），这样落盘扩展名是真实的 `.mov` 而不是默认 `.mp4`；顺带用这次响应的 `Content-Length` 填 `-list` 的大小——presigned GET 地址不能用 HEAD 探（SigV4 把方法签进去了）
- 内容页解析不复用通用提取器：`/media/<code>?t=…` 没有媒体扩展名，通用规则会全部丢掉；`liurlMedia` 专抓 `<video>/<source>` 的 `/media/` 路径与带 `.m3u8/.mp4/.mov` 的引号内地址

**urlo.cc —— 年龄 + 广告门，cookie 解锁后媒体裸链直下**（`urlo.go`）

- 页面是服务端渲染的年龄门：初始 HTML 只有 `<form method="post" action="/api/age-gate"><input name="next" value="/<code>">`，没有任何媒体标签，所以通用提取必然拿不到流
- 解锁就是页面自己 JS 发的那个请求：`POST /api/age-gate`，表单 `next=/<code>&opened=1&ajax=1`，并且要带 `Origin` / `X-Requested-With: XMLHttpRequest` / 页面 Referer；少了这些头服务端照样回 `{"ok":true}` 并给 `urlo_age_ok=1`，但不发 `urlo_ad_seq=1.<ts>.<hex>`，重抓还是年龄门
- 带齐两个 cookie 重抓页面就出现 `<video src="https://media.urlo.cc/m/<YYYYMM>/<随机串>.mov">`（图片页是若干 `<img src="https://media.urlo.cc/...jpg">`）
- 媒体在 `media.urlo.cc`，不校验 cookie 也不校验 Referer，拿到 URL 就是普通直链；图片页本身没有视频，`extractUrlo` 对纯图集返回空结果不算失败，交给 `-images` 那一轮用同一个 cookie jar 读图
- 短码取自门页隐藏字段 `next` 的值，缺了退回 path 第一段；`media.urlo.cc` 不算页面域名（`isUrloURL` 排除）

**load.tw —— 18+ 确认 + 密码表单（同一 URL 的表单 POST，session cookie）**（`loadtw.go`）

- 短链 `https://load.tw/<code>` 先返回一个 18 岁确认表单（`<input name="_confirm_adult" value="1">` + `_csrf`），POST 回同一 URL 后 302 回 `/<code>` 并种下年龄 cookie；带密码保护的分享随后显示密码表单（`<input name="password">` + `_csrf`），同样 POST 回同一 URL 解锁
- 解锁后的内容页把附件放在 `<div class="media-stack">` 容器里：`<img src="https://storep.load.tw/u/…jpg">` 和 `<video src="https://storep.load.tw/u/…mp4">`；媒体在 `storep.load.tw`，裸链直接可下
- 页面其余部分还有 logo、house-ad 横幅（`storep.load.tw/ads/…webp`）、博客封面等站外图，所以 `loadtwMedia` 只解析 media-stack 容器，并且 `-images` 的通用图片扫描对 load.tw 页面跳过（避免重复和广告图）
- 错密码时 POST 后页面仍停在密码表单，直接报 wrong password；`storep.load.tw` / `store.load.tw` 媒体域不算页面域名（`isLoadtwURL` 排除）

**twgo.cc / twgocdn.cc —— 另一套密码门（TWGO），JSON 解锁 + 带 k token 的查看页**（`twgo.go`）

- `twgocdn.cc/t/<code>` 302 到 `twgo.cc/<code>`；门页表单 `#tw_pw_form` 带隐藏的 `code`、`pp_t`、`pp_n` 和 `pp_a`（`data-pp` 种子，同一套 FNV 变体哈希 `computePpA`），密码字段名就是 `password`
- 解锁：`POST /unlock.php`（`code` / `pp_t` / `pp_n` / `pp_a` / `password`，`Accept: application/json`）→ `{"type":"SUCCESS","go":"https://twgocdn.cc/t/<code>?k=…"}`；错密码回 `{"wrong":true,"text":"密碼錯誤"}`
- 查看页只能通过 `go` 地址的 k token 打开，页面里是 `<video><source src="https://i1.twgocdn.cc/…mov">`；`twgoMedia` 只认 `iN.twgocdn.cc` 上的媒体，过滤掉 `twgo.cc` 自身的新闻封面等资源
- 解锁响应里的 PHPSESSID 留在 client 的 cookie jar 里，同时把 Referer 设成 go 地址后再抓查看页

**mork.ro —— 签名链绑定页面会话，改走站点自带的 ?mf=1 渲染**（`mork.go`，自动生效，不需要 `-ex`）

- 页面把媒体写成 `<source src="https://r2.mork.ro/media/private/<date>/<uuid>.mov?verify=<ts>-<hmac>" data-media-fallback data-media-idx="0" data-media-ttl="14212">`。这个 `verify` 链**绑定加载页面的那次浏览器会话**：不带 cookie/JS 的普通客户端实测 403（`data-media-ttl` 写着 4 小时也没用）
- 站点自己的 JS 有兜底：带上 `mork_mf3=1` 重新渲染 `GET <page>?mf=1&mr=403&mw=<ms>`，页面就吐 **R2 预签名地址**（`https://<acct>.r2.cloudflarestorage.com/...&X-Amz-Signature=...`），不需要任何 cookie，Range 正常
- 所以 `extractMork` 先抓普通页拿 `<source>` 顺序（按 `data-media-idx` 对齐），再用 `?mf=1` 渲染换签名链；渲染失败就退回页面里的 `verify` 链，不会因为这一步挂死
- 唯一约束：`X-Amz-Expires=600`，签名 10 分钟。签名在请求开始时校验，下载本身可以超过 10 分钟；但如果下载失败要重试，就得重新跑一次（重新取签名）

**这几家的媒体 CDN 都有防盗链**（`r2limit*.lurl.cc`、`mpr*.myppt.cc` 等），裸拉 403；`-ex` 流程下载时 Referer 会切成完整页面 URL，一般无需手工处理。myppt 页面在短时间内连续抓取时会回 403「存取已暫時受限」，隔几秒重试即可，不必急着上代理。

仅用于你有权下载的内容。
