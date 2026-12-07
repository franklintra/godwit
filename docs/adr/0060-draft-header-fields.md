---
status: proposed
---

# 草稿可以带自己的邮件头字段，但不能带 Godwit 自己写的字段

替用户写草稿的程序想在之后认出对方的回复。常见做法是在它起草的邮件上加一个自己的头字段，比如 `X-Example-Session: <id>`：回复的 `In-Reply-To` 指向一个 Message-ID，程序在那封邮件上找到自己的标记。别的邮件客户端也接受任意字段（RFC 6068 的 `mailto:` 链接就允许）。Godwit 的草稿只有固定的几个字段，程序没法给自己写的草稿打标记。

## 决定

- **`Draft.Headers` 是一个有序的名称和值的列表。** 它和草稿一起存（`drafts.headers`，JSON），`GetDraft` 读回，发送时由 `mail.Build` 按顺序写在 Godwit 自己的字段之后。发件箱条目是生成好的邮件，所以定时发送和撤销后重发都保留它们。
- **`SaveDraft` 收到 nil 时保留已存的字段，否则整体替换。** 本机 API 上 JSON `null` 或缺省的 `Headers` 保留原值，`[]` 清空。撰写窗口保存时不带这个字段，所以自动保存不会丢掉程序的标记；改字段和其他保存一样是一个新 revision，所以针对旧 revision 的批准会失败（[0043](0043-program-drafts-approve-and-send.md)）。
- **`mail.CheckHeaders` 决定草稿能带哪些字段**，保存时检查一次，生成邮件时再检查一次，存进库里的行也绕不过去：
  - 名称是 RFC 5322 的 `field-name`（除冒号外的可打印 ASCII），以规范大小写保存，显示的就是发出的；
  - 值是不含换行和控制字符的 UTF-8 文本，任何值都不能结束自己的字段再开一个新字段（头注入）；非 ASCII 的值按 RFC 2047 编码，长值折行；
  - 最多 32 个字段，名称最长 76 字节，值最长 900 字节，不折行也能满足 RFC 5322 的 998 限制；
  - 拒绝：Godwit 自己写的字段（From、To、Cc、Bcc、Subject、Date、Message-ID、In-Reply-To、References、MIME-Version、`Content-*`、`X-Godwit-*`），中继和签名方加的字段（Received、Return-Path、`Resent-*`、DKIM-Signature、`ARC-*`、Authentication-Results、Received-SPF），Autocrypt 和 OpenPGP（回复用哪把钥匙加密），以及每一个会让邮件去往收件人之外地址的字段：Sender、Reply-To、Mail-Reply-To、Mail-Followup-To、Disposition-Notification-To、Return-Receipt-To、Errors-To。
  - 被拒的字段让保存失败，返回带类型的 `*mail.HeaderError`（错误 code `invalid_header`，detail 为 `{Name, Problem}`），错误里从不回显值。
- **Reply-To 仍是草稿的 `ReplyTo`。** 它是撰写窗口显示、可以编辑的地址；再开一条设置它的路，程序就能设一个窗口不当作回复地址显示的值。
- **被拒的字段里，有正当用途的改成草稿字段。** `Draft.ReadReceipt` 请求已读回执（Disposition-Notification-To），只发回 From 地址，没有调用方能指定回执去哪里。密送和回复地址就是草稿的 `Bcc` 和 `ReplyTo`，`godwit mcp` 的草稿工具现在用 `bcc` 和 `reply_to` 设置它们。每个批准界面都列出密送、回复地址和已读回执。
- **`mailto:` 链接只保留 `X-*`、Keywords 和 Comments。** RFC 6068 允许任何字段，但网页上或邮件列表 List-Unsubscribe 里的链接是陌生人的，它的查询串常带着并非邮件头的跟踪参数（`utm_source=…`），RFC 6068 第 6 节也提醒不要照单全收。给草稿打标记的程序用 `X-`。过滤后再走同样的检查，值里埋的链接引用和主题里的一样被解除。
- **发送时字段值和草稿的其他文本一样处理：** 链接引用展开，脱敏占位符换回原值（[0025](0025-mask-at-cloud-egress.md)）；有占位符换不回来就不发送。
- **用户在每个决定发送的地方都看得到它们：** 撰写窗口字段下方折叠的「附加邮件头（n）」一行（只读），草稿文件夹「批准并发送」的右侧，MCP 发送确认，以及 `godwit mcp` 的 `show_draft` 卡片。

## 外发

没有新的外发。头字段只随用户自己发出、批准（批准并发送、MCP 发送确认）或在「通过 MCP 发送」下允许（[0023](0023-mcp-send-setting.md)）的发送一起走，去往那次发送列出的收件人。拒绝列表去掉了所有会让邮件本身，或者对它的回复、回执、退信去往批准界面没列出的地址的字段。`SaveDraft` 本来就在 `full` 和 `mcp` 里；`godwit mcp` 的 `create_draft` 和 `update_draft` 多了可选的 `headers`、`bcc`、`reply_to` 和 `request_read_receipt`，工具描述写明了它们。

## Considered Options

- **接受除 Godwit 自己写的之外的任何字段**：程序就能通过一次批准界面列着别的收件人的发送，把已读回执或回复引到第三方（Disposition-Notification-To、Mail-Followup-To）。
- **保留 `mailto:` 里所有通过检查的字段**：跟踪参数会变成用户邮件上的头字段，陌生人的链接也能加上用户没要过的字段。
- **单独的 `SetDraftHeaders` 方法**：避开 nil 和空列表的区别，但程序写一封草稿要两次调用、两个 revision；nil 规则和撰写窗口只保存自己编辑的东西的做法一致。
- **在撰写窗口里编辑**：以后可以做；只读显示已经够用户在发送前作决定。
