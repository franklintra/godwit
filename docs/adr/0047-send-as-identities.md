# 发件身份是账户的记录：只决定 From，信仍从账户发出

到现在为止，一个账户只能以自己的 `Name <Email>` 发信。很多人用同一个邮箱以几个名字和地址发信：Gmail 的「用这个地址发送邮件」（在 `me@company.example` 里以 `contact@company.example` 发）、Microsoft 365 的共享邮箱、整域收信（catch-all）的域名，或者同一地址的另一个名字。MailMate、Thunderbird 和 Apple Mail 都叫它 identity 或 alias。Godwit 把它做成**发件身份**（`Identity`，见 GLOSSARY）：账户下的一条记录，不是一种新账户。

ADR [0036](0036-local-archive-account.md) 里的「发件身份」泛指账户发信用的地址，这里给它一个具体的形状。它和后端的消息身份（`backend.IdentityStable` 等，ADR 0034、0037）无关。

**身份是一个 From，不是一个邮箱。** 它有显示名（空：用账户的）、地址、可选的 Reply-To、可选的签名（空：用账户的）和一个默认标记，没有服务器也没有凭据。以身份发的信仍从所属账户的发信服务器发出，以账户登录，信封发件人（`MAIL FROM`）仍是账户地址。账户另设了 SMTP 用户名时例外：发信服务器是另一家服务商的，账户地址不属于登录的用户，这类服务器多按登录检查 `MAIL FROM`，所以信封发件人用信的 From 地址，和 Apple Mail、Thunderbird 一样。允不允许以这个地址发信由服务器决定：Gmail 对验证过的地址原样发出，其他 From 改写成账户地址；Microsoft 365 要有「代理发送」或「以…身份发送」权限，否则拒收；多数 SMTP 服务器接受任何 From，对齐交给 SPF 和 DMARC。添加身份时 Godwit 不检查这一点：检查要试发一封信，而发送时服务器的回答本来就会像别的拒收一样显示在发件箱里。JMAP 是例外：JMAP 服务器按提交时指定的 `Identity` 检查 From，所以 JMAP 后端按 From 地址选服务器上的身份（先精确匹配，再 `*@domain`，再 `*`），用它的地址作为提交的信封发件人；服务器上没有时退回账户自己的。

**草稿记住身份。** `drafts.identity_id`（NULL：账户自己的地址）由 `NewDraft` 设定，由 `SetDraftFrom(draft, account, identity, revision)` 修改；撰写窗口的发件人菜单列出每个账户的地址和它的身份，选哪项就调它。和 `SetDraftAccount` 一样，切换是单独的一个 revision，正文的签名块换成身份的签名，身份没有签名时用账户的。草稿原来没有 Reply-To，或者是上一个身份的 Reply-To 时，才换成新身份的；用户自己填的保留。`SetDraftAccount` 照旧可用，它选目标账户的默认身份。`SetDraftSignature`（#911 的签名菜单）只换签名，身份不变。`GetDraft` 返回 `Draft.From`，即草稿发出时的 From，发件箱、MCP 发送确认、Wit 的发件人信息和程序都读这一个值。

**新邮件用默认身份，回复用原邮件发到的地址。** 和 MailMate、Thunderbird 一样，回复和转发选 From 是用户自己某个地址的那个身份（用户自己发的信沿用当时的身份），否则依次看 To、Cc。同一地址有几个身份时，默认身份优先，然后是账户自己的地址，然后是最早添加的。原邮件没有发到用户的任何地址（邮件列表、密送）时，用默认身份。`Delivered-To` 不存储，所以不参考它。

**身份的地址算用户自己的。** Godwit 判断「这封是不是我发的」的地方，身份的地址都和账户地址一样算：回复收件人（全部回复去掉用户的所有地址，回复自己的信则沿用它的收件人）、会话列表显示的发件人、按主题归并会话时的共同参与人、联系人和头像（跳过自己的地址）、回复状态、快捷回复，以及 MCP 发送确认里的「首次联系」收件人。安全扫描的「自己发的信」豁免例外：它只读收到的信，身份多是共享或角色地址（billing@、support@），正是钓鱼信冒充的发件人，所以只豁免账户地址。

**本机 API。** `ListIdentities`、`AddIdentity`、`UpdateIdentity`、`RemoveIdentity` 和 `SetDraftFrom` 在 `full` 里。`mcp` 角色得到 `ListIdentities`（读已存的数据）和 `SetDraftFrom`（写草稿，和 `NewDraft`、`SaveDraft` 一样审计），`godwit mcp` 的 `create_draft` 因此能接受可选的 `from`。两者都遵守 `mcp` 的访问范围（ADR [0045](0045-mcp-access-scope.md)）：范围外账户的身份不列出，`SetDraftFrom` 对范围外的草稿、账户或身份的回答和不存在时完全相同，也不写审计行。添加或修改身份不产生 egress：草稿要等用户（或已经允许发信的程序）发送才会离开本机，身份只改变这封草稿的 From、Reply-To 和签名，和 `UpdateAccount` 改账户的名字和签名一样。

## Considered Options

- **把身份做成一个独立账户**，共用另一个账户的凭据：所有账户列表（侧栏、同步、统一收件箱）都要跳过它，删掉真实账户时它还会留下。
- **草稿里可自由填写的 From**（`Draft.From` 可写）：简单，但签名和 Reply-To 跟不上，回复选不了它，也分不出哪些地址是用户自己的。
- **自动导入 Gmail 的「用这个地址发送邮件」**（Gmail API 的 `users.settings.sendAs.list`）：只有 Gmail API 账户不新增 egress 就能访问这个接口（IMAP 账户要连新的主机），先不做；导入的身份和手动添加的是同一种记录。
- **SMTP 的信封发件人用身份地址**：Gmail 和 Microsoft 365 看的是登录的用户，不看 `MAIL FROM`；按登录检查 `MAIL FROM` 的服务器反而会拒收，所以信封发件人保留账户地址（另设 SMTP 用户名的账户除外，见上）。

## Consequences

- 存储：`identities(account_id, name, email, reply_to, signature_id, is_default)`，`(account_id, email, name)` 唯一；`drafts.identity_id` 带 `ON DELETE SET NULL`。删除身份后它的草稿以账户地址发出，删除账户时一起删除它的身份。
- 本地归档账户不能有身份（`ErrLocalArchive`）；只收信的账户可以有，但 SMTP 恢复之前不发信。
- `events.IdentitiesChanged` 通知界面重新读取。
- 设置 › 账户里多一个「发件身份」分组，可以添加、修改、删除和设为默认；撰写窗口的发件人菜单在每个账户地址下列出它的身份。
- 账户的导出和导入暂不包括身份。
