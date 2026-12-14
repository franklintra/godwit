---
status: proposed
---

# 邮件正文放进自己的表 `message_bodies`，已有正文在后台分批搬过去

今天一封邮件的纯文本和 HTML 正文直接存在 `messages` 里（`body_text`、`body_html`）。正文占了这张表的绝大部分：一封通知或订阅邮件的 HTML 常有几十 KB，比一页大得多。SQLite 把这样一行的开头放在叶子页上，其余放进溢出页链，读正文之后的列要沿着链走。于是列表、计数、视图、回复状态、安全扫描这些只读元数据的查询，冷启动时要走过几乎整个文件的正文页；页缓存装不下，它们就慢，而且一直占着界面在等的那条数据库连接。

## 决定

- **正文存在 `message_bodies`**（`message_id INTEGER PRIMARY KEY, body_text, body_html`）。主键就是 rowid，读一封是一次 B 树下降。`body_text` 在前，读纯文本不会走过 HTML。表没有外键：同步先写正文、再写邮件（见下）；触发器 `messages_bodies_ad` 随邮件一起删除正文。
- **`messages.body_text` 和 `messages.body_html` 保留**，正文搬走后为 NULL。一封邮件的正文只在一个地方：`message_bodies` 里，或者还在行内（迁移前存的、后台搬移还没走到的行）。
- **读的人取正文表的值，没有就取行内的值**：`COALESCE((SELECT body_text FROM message_bodies WHERE message_id = m.id), m.body_text)`，统一走一个辅助函数（`core/bodysql.go` 的 `bodyText`、`bodyHTML`；`store.BodyTextSQL`、`BodyHTMLSQL`）。Go 读到的值统一过 `store.BodyString`，以后存储形式变了（比如压缩），读的地方都不用改。`TestBodiesReadThroughHelper` 在任何别的地方读这两列时失败。
- **同步和本地导入先把正文写进 `message_bodies`**，在邮件自己的事务里，用 SQLite 本来会给这封邮件的 id（越过 `sqlite_sequence`、最大的邮件 id 和最大的正文 id），再用这个 id 插入邮件，行内两列为 NULL。每封邮件都有一行正文，空正文也有。
- **全文索引的行和内容不变。** 迁移重定义两个触发器、新增五个：`messages_au` 只在主题和发件人变化时触发（原来的也在 `body_text` 变化时触发，搬移把行内正文置 NULL 会清空索引里的正文）；`messages_ai` 优先从 `message_bodies` 取正文，所以先写正文的邮件只写一次索引行；`messages_bodies_ad` 随邮件删正文；`message_bodies_ai` 给没带正文插入的邮件补索引；`message_bodies_au` 在正文变化时重建索引；`messages_body_move` 和 `messages_body_move_au` 把任何仍写进行内的正文（旧代码路径、测试）立刻搬进 `message_bodies`，并保持索引正确。所以迁移之后，搬移走过的行不会再出现行内正文。
- **已有正文由后台补齐（backfill）分批搬移。** 迁移只建表、换触发器，并在 `meta` 里记 `bodies_move = pending`（没有邮件的新数据库直接记为 `done`），不搬任何正文：在一个大邮箱上一次搬完会让第一次启动卡上几分钟，还要两倍磁盘。`core` 在启动后（和 `Reclaim` 一起）跑 `store.Backfills`：
  - 每批约 20 ms 或 2 MB，之后至少暂停 30 ms，且不短于这一批用的时间，所以搬移最多占数据库一半的时间；批大小按上一批的耗时调整。
  - 每批是一个事务：把正文复制进 `message_bodies`，再把行内置 NULL，并把游标（`meta` 的 `bodies_move_cursor`）推进。崩溃或退出发生在两批之间，每封正文仍然只在一个地方；下次启动从游标继续。
  - 每批只看游标之后 4,096 个 id 里仍有行内正文的行，所以游标只用来跳过，不决定对错，也没有一批会扫全表。
  - 磁盘剩余不到 512 MB 时暂停，记一次日志，稍后再试。
  - 游标越过最大的 id，`bodies_move` 记为 `done`。

## 备选方案

- **迁移里一次搬完。** 迁移是一个事务：大邮箱上要占住写连接几分钟，WAL 也要装下全部正文。分批只要一批的空间加 WAL：每批的 UPDATE 释放的溢出页，下一批的 INSERT 接着用。
- **把其他大列或少读的列也搬走**（`auth_results`、`list_*`、`snippet`）。加起来不大，而且最热的查询正要读它们，搬走只会给它们多加一次查找。
- **正文存成文件。** 按主键读一个几十 KB 的值，和打开读一个文件花的时间差不多；文件却要自己管 fsync 顺序、崩溃后的孤儿清理，导出和备份也不再能在数据库里找到邮件。
- **现在就压缩。** 压缩 `body_html` 是在这张表之上的另一步，见后续 ADR。

## 后果

- 只读元数据的扫描不再走正文页，`messages` 表小到能留在页缓存里。
- 搬移期间界面照常读写：读的人两处都认，写的人只写正文表。
- 搬移不碰全文索引的数据：影子表逐字节不变。新邮件的索引行只写一次，带着正文。
- 一个仍把正文写进行内的写入方要多付一次正文写入（`messages_body_move*`），热路径都不走这条路。
- 和每个迁移一样，迁移之后旧版 Godwit 打不开这个数据库（`ErrNewerDatabase`）。
- 以后的迁移不能再从 `messages.body_text`、`body_html` 读正文或重建索引：`TestMigrationsNameBodyColumns` 在新迁移提到这两列时失败。重建 `messages` 表时要保留邮件 id。
- 没有外发（egress），没有新的 `core.Service` 方法，本机 API 和 MCP 不变。
