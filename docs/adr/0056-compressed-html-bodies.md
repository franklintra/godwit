---
status: proposed
---

# `message_bodies` 里的 HTML 正文按 zstd 压缩存储，后台补齐、`Reclaim` 分步归还空间

[0055](0055-mail-bodies-in-their-own-table.md) 把正文搬进了 `message_bodies`，但文件没有变小：正文仍然占数据库的大部分，其中又以 HTML 为主（订阅邮件和通知的 HTML 动辄几十 KB，纯文本通常只有几 KB）。文件越大，系统页缓存能留住的部分越少。

## 决定

- **`message_bodies.body_html` 存成 zstd 帧**：klauspost 的 `zstd`，level 3（`SpeedDefault`），1 MB 窗口，带校验和。值的类型就是格式：TEXT 是明文 HTML，以 zstd 魔数（`28 B5 2F FD`）开头的 BLOB 是压缩帧，不加标志列。只压缩 128 字节以上、而且至少能省八分之一的正文。
- **`body_text` 保持 TEXT。** SQL 要读它：全文索引触发器、规则预览（`LIKE`、`instr`）、群发邮件检查。它只占正文的一小部分。
- **Go 读正文一律经过 `store.BodyString`**，它会解压帧（进程共用一个解码器），所以读的地方都不用改。SQL 只能原样返回 `body_html`：`TestBodiesNoSQLOnHTML` 在语句比较、搜索、测量它，或者 `bodyHTML` 不是单独出现在选择列表里时失败。
- **写入方不变。** 同步、本地导入和正文触发器照旧写明文 HTML。迁移加两个触发器（`message_bodies_zstd_ai`、`message_bodies_zstd_au`），把每个 128 字节以上的明文 HTML 的 id 放进队列表 `message_bodies_plain(message_id, seq)`，`seq` 记写入次数。任何写入方、任何 id 都会入队：一封老邮件后来才取到的正文也一样。
- **已有的明文由后台补齐 `bodies_zstd` 处理**，排在 `bodies_move` 之后（它压缩的正是搬过来的行）。迁移在 `meta` 里记下当时 `message_bodies` 最大的 id（`bodies_zstd_end`）；补齐把这个 id 以内的明文行按 id 顺序喂进队列，每批只读固定数量的行头。从行内正文升级的数据库，迁移时 `message_bodies` 还是空的，搬移本身会经触发器把每一行入队。
- **一批的做法：** 取一批队列 id，在事务之外用 Go 压缩它们的 HTML，再在一个短事务里写回：只有行里仍是读到的那个值才写帧，只有 `seq` 没变才出队。批处理期间被改写的正文会保留新值，并留在队列里等下一批。喂完、队列空了，`bodies_zstd` 记为 `done`。没有邮件的新数据库在迁移时直接记为 `done`。
- **之后的新邮件由 `Reclaim` 压缩**（每 10 分钟一次），先清队列，再归还空闲页。补齐进行中 `Reclaim` 不压缩（由补齐来做），但照常归还空闲页：补齐在磁盘快满时会暂停，这时空闲页更要还给文件系统。
- **`Reclaim` 改成分步：** 每步 `incremental_vacuum` 以 20 ms 为目标，步长按上一步调整，之后让出写连接至少同样长的时间（至少 30 ms）。原来一步 64 页、连续执行，空闲页多时会占住写连接几分钟。补齐本身不归还页：`incremental_vacuum` 一次挪一页，大邮箱要归还的空间以 GB 计，要是补齐等它做完，每次启动都要忙上很久。

## 备选方案

- **也压缩 `body_text`。** 能再省一些，但 SQL 就读不了它了。
- **训练字典。** 还能再小一成左右，但要存一个带版本的产物。
- **写入时压缩。** 要改同步的热路径和正文触发器，而新邮件往往一到就被打开。
- **在补齐里归还空间。** 补齐会因此慢好几倍，速度上没有收益。
- **整库 `VACUUM`。** 整个文件过一遍 WAL，需要两倍文件大小的空闲磁盘，还要占住写连接几分钟。

## 后果

- 补齐结束、`Reclaim` 归还空间之后，文件明显变小；归还之前，这些页是文件里的空闲页，SQLite 会复用。
- 读一封正文要解压：一般邮件约 0.1 到 0.3 ms，最大的几封几毫秒。
- 新邮件最多保持 10 分钟明文（直到下一次 `Reclaim`）。每次写正文还会写一行很小的队列行。
- 多一张表、两个触发器。
- 和每个迁移一样，迁移之后旧版 Godwit 打不开这个数据库（`ErrNewerDatabase`）。
- 没有外发（egress），没有新的 `core.Service` 方法，本机 API 和 MCP 不变。
