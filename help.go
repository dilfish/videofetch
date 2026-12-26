package main

// helpText is the full -h/--help output. It is written for both humans and
// coding agents: the 推荐流程 section spells out the list -> pick -> verify
// loop, and every flag documents its default and its -list row semantics.
const helpText = `videofetch — 网页视频/图片抓取下载器

给一个网页 URL，自动提取页面里的视频流（直链 mp4/webm/mov/avi/flv/ts、HLS m3u8）
和 <img> 图片附件并下载。支持 Range 断点续传（见“行为细节”）、HLS AES-128
解密、防盗链 Referer/UA、HTTP/SOCKS5 代理，以及 lurl.cc / lurlcdn.cc / myppt.cc /
drrop.cc / liurl.cc / twgo.cc 密码解锁、load.tw 年龄+密码门、urlo.cc 年龄门、mork.ro 会话签名链自动转换。

用法
  videofetch -url <页面URL> [flags]     # 提取并下载（默认下载全部行）
  videofetch -url <页面URL> -list       # 只列出发现的流/图片，不下载
  videofetch -serve [flags]             # 运行下载目录的 HTTP 管理服务
  videofetch -v                         # 打印 Go build 信息并退出

推荐流程（agent 按此执行）
  1. 先 -list 看清楚有哪些行：每行 = 一个播放器（或其一路变体）或一张图片，
     行号 1-based，下载命名与行号一一对应
  2. 直接下载（全部行）或用 -pick 选行号
  3. 校验结果：行数与落盘文件数一致；file 应识别为真实媒体（ISO Media 等）
     而不是错误页/零字节

示例
  videofetch -url https://example.com/post.html -list
  videofetch -url https://example.com/post.html              # 下载全部行
  videofetch -url https://example.com/post.html -pick 1,3-4  # 只下第 1、3、4 行
  videofetch -url https://example.com/post.html -pick 1 -quality h264
  videofetch -url https://example.com/post.html -images      # 同时提取 <img> 图片
  videofetch -url https://example.com/post.html -proxy socks5://127.0.0.1:1140
  videofetch -url https://example.com/post.html -referer https://example.com/ \
             -ua "Mozilla/5.0 (Windows NT 10.0; Win64; x64) ..."
  videofetch -url https://lurl.cc/h3Uvq -list -ex -pass 1113      # 密码解锁
  videofetch -url https://myppt.cc/s/AbCdE -list -ex -pass 1113   # 同一套密码门
  videofetch -url https://drrop.cc/v/0728148421 -list -ex -pass 6666
  videofetch -url https://liurl.cc/jBC52P -list -ex -pass 1211     # LiURL 密码门
  videofetch -url https://twgo.cc/iwCDXS -list -ex -pass 1226      # TWGO 密码门
  videofetch -url https://urlo.cc/kQIFpKG -list -ex -images       # urlo.cc 年龄门
  videofetch -url https://load.tw/kcz9IR -list -ex -pass 1219 -images  # load.tw 年龄+密码门

输出命名
  每次运行生成一个 5 位随机小写前缀，文件为 <前缀>.<行号>.<扩展名>，
  行号与 -list 的行号一一对应。图片保留自身扩展名（.jpeg 归一为 .jpg）；
  URL 无扩展名时默认 .mp4。文件生成在当前目录。

主要 flags
  -url        页面地址（也可作为第一个位置参数）
  -list       只列出发现的流，不下载。HLS 行显示 时长/分片数/分辨率
              （需请求播放列表），直链/图片行显示文件大小
  -pick       只下载指定行；1-based，与 -list 行号一致；支持 1,3 / 1-4 /
              2,5-6 混合写法
  -quality    best | lowest | h264 | h265。master 播放列表按带宽挑；
              同一播放器带 h264/h265 双路时 -list 只显示 h265（体积小），
              要 h264 需 -pick 行号 + -quality h264
  -images     同时提取 <img> 图片附件，作为 kind=image 的行参与 -list/下载。
              懒加载属性 data-src/ess-data/file/iyl-data 优先于 src（反广告
              占位图在 src 里也不会污染结果）；同域图片（logo/头像/表情）
              自动跳过；单张失败只打印警告并跳过，不中断整批。
              canvas_img('<url>') 画到 <canvas> 的附件（lurl.cc 照片页）
              也会被抓成 label=canvas 的行，这类调用不做同域过滤。
              注意：-pick 引用图片行时，本次运行必须带 -images，
              否则图片行根本不会被提取，行号会越界
  -ex         常规提取不到流时，尝试站点解锁流程（当前支持 lurl.cc /
              lurlcdn.cc / myppt.cc 的密码门、drrop.cc 与 liurl.cc 密码视频、
              twgo.cc / twgocdn.cc 密码门、load.tw 年龄+密码门、urlo.cc
              年龄+广告门）。页面本来就没锁时自动退回普通提取
  -pass       -ex 解锁流程用的密码。
              lurl.cc / lurlcdn.cc / myppt.cc 属同一套密码门：页内 JS 的
              pp_a 反爬哈希在本地复算 → POST session.php（跟随重定向到真正
              出表单的域名）→ 带 session cookie 重抓页面。myppt 的字段名是
              混淆的（GETdpcha2omin / encrypt_pass_xxxxx / pasahaicsword），
              还带一个必须留空的行为陷阱（myppt_fuck），按 placeholder 与
              字段前缀识别而不是写死名字。注意这套门对错误密码也可能回
              SUCCESS，真实判据是解锁后页面有没有媒体，拿不到会报
              "wrong password?"
              drrop.cc: POST /api/verify-password 换签名流地址（token 5
              分钟有效、支持 Range、不绑 cookie）；错密码直接报
              wrong_password
              liurl.cc: POST /api/unlock/<code> 换带 token 的内容页
              （/v/<code>?t=…），再解析 /media/<code>?t=… 的 302 落地地址。
              token 1 小时有效、不绑 cookie 也不校验 Referer；错密码回 401
              并带上站点原文（密碼錯誤，請再試一次）
              urlo.cc: 页面受年龄+广告门保护（无需密码），POST /api/age-gate
              拿 urlo_age_ok/urlo_ad_seq cookie 后重抓内容页；媒体在
              media.urlo.cc，裸链直接可下
              load.tw: 短链先过 18 岁确认表单（POST _csrf + _confirm_adult=1），
              有密码保护的再过密码表单（POST _csrf + password，同一 URL，
              session cookie 走 jar）；内容页只取 media-stack 容器里的
              <img>/<video>（storep.load.tw 裸链），不扫页面其他图片。
              错密码时页面仍停在密码表单，直接报 wrong password
              twgo.cc / twgocdn.cc: 门页表单 code/pp_t/pp_n/pp_a（同一套
              pp_a 反爬哈希）→ POST /unlock.php 回 JSON 的 go 地址
              （https://twgocdn.cc/t/<code>?k=…）→ 抓 go 页面取 <source>
              直链（CDN 在 iN.twgocdn.cc）；错密码回 wrong+text
  -proxy      http://host:port 或 socks5://host:port；socks5h 同义（DNS 在
              代理端解析，可避开本地 DNS 污染）
  -referer    防盗链 Referer，默认页面自身 origin
  -ua         User-Agent，默认 Chrome 126 (macOS)
  -workers    HLS 分片下载并发数（默认 8）
  -timeout    HTTP 响应头超时秒数（默认 60）；响应体读取超过该时长没有新数据
              也会中止，避免连接卡死
  -serve      运行 HTTP 文件管理服务；-addr 监听地址（默认 :8080，即所有网卡，
              启动日志会打印局域网地址；用 127.0.0.1:8080 可限制为本机）、
              -dir 服务目录（默认 .）。同网段设备可以访问页面，也能通过
              DELETE /api/videos/<name> 删除视频（该接口没有鉴权），公共网络慎用
  -v          打印 Go build 信息并退出

行为细节
  - 直链续传：最多尝试 5 次。只有服务器返回过 206 Partial Content 才会断点
    续传；首次传输就中断（没拿到 206）不会重试，直接报错。服务器在中途改回
    200 时从头重下
  - HLS：自动解析 master 多码率列表、AES-128 解密、并发下分片；系统有
    ffmpeg 时把 TS 转封装为 mp4，没有时文件仍以 .mp4 命名但内容保留原始
    TS（会打印提示，可稍后用 ffmpeg 转封装）
  - 图片批下载中某张 404/TLS 失败只跳过该张，其余照常
  - 需要登录才可见的媒体（受保护账号、敏感内容）抓不到属正常现象
`
