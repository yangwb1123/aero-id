# D13-A：固定链头、有界审计核验

新增后端 `GET /v1/audit/verify-page` 与
`/aero_id.v1.AuditLedgerService/VerifyAuditChainPage`；不改变旧
`GET /audit/verify`、Anchor、既有哈希规范或 Go `AuditLedgerService` 四方法。
控制台从原审计事实进入有界分区工作流，见 [控制台契约](../clients/aero-account-console-contract.md#固定链头的有界审计核验)。全库实时快照、WORM 证书和生产合规验收超出本接口的证据范围。

## 请求

首次：`?source=aero-id&partition=<原分区>&limit=50`。续页：仅
`?cursor=<服务端原样返回值>` 即可；若重复 source/partition/limit，必须与原请求精确一致。
分页状态不是授权，允许重读同一 cursor，但每次重新认证、检查当前 `audit.read` 并追加新读取事实。

- source 为 1–128 UTF-8 字节，partition 为 1–256 字节；拒绝控制字符、非法 UTF-8、边界空白，**不 trim**。
  保留原租户分区编码 `verifiedTenant + ":" + partition`。返回 partition 是该 canonical 分区，
  不是可再次自动加前缀的首请求输入。每条 SQL 还显式约束 `tenant_id`，不把前缀当授权。
- 仅 source/partition/limit/cursor；拒绝未知、重复、空值、坏转义 query。
  HTTP query 原文最多32KiB；limit 省略为50，显式值为规范十进制1–100；不能传 tenant、SQL/path 或 proof state。
  gRPC 使用类型化字段，拒绝 unknown fields 和非法范围。
- 仅完整 `Verified` identity 上下文；actor 与 identity UID 一致，且 tenant/client/issuer/subject 必须有效。
  不接受 UID-only。service 与 transport 独立执行当前 audit.read；权限未知或故障不 grant。
  app 传入原 permissionChecker，不新增身份源或 legacy fallback。

## 页证据与终结

HTTP 仍为 `{"data": ...}`，并使用 `Cache-Control: no-store`。页含 source、canonical partition、
固定 `head`、本页终点 `last`、`page_start_sequence/page_count/verified_count`、limit、
next_cursor、complete、verified、empty、status。两个端点均含原 row ID、chain_sequence、record_hash、signature_version。
所有 HTTP sequence/count 为规范非负十进制**字符串**；gRPC 对应 int64，不经过 float64。
`verified_count` 是从 sequence 1 开始的已核验累计记录数，不是全库 Count。

- `in_progress`：complete=false、verified=false，next_cursor 非空；不能当作整链核验通过。
- `verified`：非空，complete=true、verified=true；终点 ID/sequence/hash/signature_version 与原 head 全部一致；cursor 为空。
- `empty`：complete=true、empty=true、verified=false；head/last 为零值、计数为0。
  仅说明这次租户/来源/分区没有可核验记录，**不是完整性证明**。

首次读取捕获原始 head，后续固定 `sequence <= head.sequence`。页内使用只读 repeatable-read 事务，
跨页不是同一 MVCC 事务。并发 append（包括读取审计推进同一分区）不改变原 head 或范围。
每次续页重核固定 head 与前页边界的 ID/sequence/hash/signature version。已看历史在页间被特权改写、
保留删除或全链重写，不能据此接口宣称持续不可变；没有外部锚定、WORM、保留/Legal Hold 或跨区接受。

## 有界读取与验链

沿现有 `(source, partition_key, chain_sequence)` 索引做严格升序 keyset，非 offset，
不从头重扫或无界 Find/Count。每页最多100行，payload 最大64KiB，整行 PostgreSQL JSON 文本最大80KiB，
总页字节预算8MiB；SQL CASE 在驱动接收**之前**把过大行替换为 NULL 并返回尺寸，随后拒绝该页，
不会先把超大 payload/其他文本加载到应用再检查。每页仓储总 context 上限3秒、每条 SQL statement_timeout 2秒。
每页固定次数的 head/边界查询，不 N+1 读整链；无 migration/config/index 改动。

新 HTTP route / RPC 在 transport coarse RBAC **之前**启动服务端5秒整体 workflow context，
覆盖两次当前 `audit.read`、仓储核验和随后的耐久读取审计 Record；直接调用 service 也有同样上限。
service 继承同一或更早 deadline，不重新获得5秒；caller/外层已有更早 deadline 时以更早者为准，
不因进入仓储或 append 续期。仓储原3秒/SQL 2秒子预算不变，不能替代整体预算。
真实 SQL/HTTP 权限依赖必须接收并遵守 context；不能声称可硬停不合作的 checker。
权限检查返回错误或过期结果均为 `audit.authorization_unavailable`；Record 失败/超时（即便依赖迟到返回 nil）
均为 `audit.ingest_failed`，不采用缓冲页或 verified。取消不是回滚证明，也不自动重放可能已提交的审计；
响应失败不保证没有 durable fact。只有新 route/RPC 采用此预算和错误映射，旧接口行为不变。

显式支持 hash version 0/1/2、signature version 0/1；继续接受原 legacy unsigned 前缀，
签名版本必须单调不降。复用原 canonicalAuditPayload、auditRecordHash 和 verifyAuditRow；
逐行检查精确 sequence 连续、previous_hash、payload hash、record hash 和 HMAC。
缺段/删除固定 head、unsupported version、篡改或签名降级均不返回成功页。

## Cursor 与审计

cursor v1 是无 padding 的规范 base64url JSON + HMAC-SHA256；最多8192字节。
使用原 audit signing key，MAC purpose 为 `aero-id/audit-verification-page/cursor/v1` 加 NUL，
与 ledger record signature 域分离。MAC 绑定 verified tenant/actor/client/issuer、source、canonical partition、
原 head、last sequence/hash/signature version/ID、limit 和首请求15分钟 expiry；续页不续期。
认证后严格反序列化并与规范编码逐字节比较，拒绝额外/重复字段、非规范数字/编码、unsupported version、
过期、篡改、换 scope/selector/limit。它不是用户 token，不存数据库、不作为授权或跨 client 使用。

独立 `auditVerificationPageFact` helper 是唯一新增 bare Record 站点。
所有成功中间/终页/空页，以及经过授权并进入仓储的失败尝试（cursor、链、预算、依赖）都追加
`audit.chain.verification_page` durable redacted sensitive-read 事实。进入仓储前的输入/授权拒绝不作为页事实。
与原 audit.viewed 一样，这类读取没有 source event/idempotency key；Record 为每次执行生成新的 ledger fact ID，
作为独立读取执行 ID（event_id 为空，不按资源或请求去重）；request ID、trace ID 保持独立。仅记录 allow-listed source/partition/status/complete/
event_count/page_limit/cursor_present，以及 target/previous 中的端点元数据；不记录 raw cursor、key、原 payload 或完整 fact。
审计失败返回 `audit.ingest_failed`/503，不能返回页、cursor 或 verified；失败核验的审计失败也覆盖原读取错误。

## 错误与验收边界

- 400 `audit.verification_input_invalid` / `audit.verification_cursor_invalid`。
- 401 verified claims 缺失/不一致；403 `auth.forbidden`。
- 409 `audit.chain_invalid`，gRPC FailedPrecondition。
- 503 `audit.verification_budget_exceeded`，gRPC ResourceExhausted；
  `audit.authorization_unavailable` / `audit.verification_unavailable`，gRPC Unavailable。
- 503 `audit.ingest_failed`，gRPC Unavailable。所有 transport 使用共享 AppError mapper，隐藏原 SQL/拓扑/哈希错误。
  新 route/RPC 的第一道权限依赖错误也为 `audit.authorization_unavailable`/503/Unavailable，
  仍拒绝缺身份（401/Unauthenticated）和无权限（403/PermissionDenied）；不经过旧通用 permission 的500/Internal分支。
  旧 RequirePermission / RPC 的权限依赖500/Internal语义保持。

新增 `TestAuditVerification*` 普通、race、typed HTTP/gRPC 与独立真实 PostgreSQL 测试。
新仓储行为回归通过公开 Repository 端口放在 service 的新测试文件中，避免改变冻结的原185项
repository relocation inventory；原测试/fixture/保护基线均不改，不以更改 guard 来接纳新测试。
PG 覆盖固定 head/并发 append、tenant SQL 谓词、同链读取审计推进、重读不去重、损坏失败事实和实际 PG append 失败不出页。
`TestAuditVerificationPostgresAuditLockDeadline` 用独立事务持有实际 append 分区 advisory 锁，
无 caller deadline 的 service 在5秒预算内返回 `audit.ingest_failed`/503/nil page，返回时锁仍持有；
随后独立释放并验证连接、后续页与审计恢复。独立 watchdog/cleanup 不给被测请求注入 timeout。
HTTP/gRPC 的真实注册链另覆盖 checker 直接错误脱敏、两层权限的同一 deadline 与旧500/Internal不变，
以及真实 app.New 的两种路由注册/认证拒绝。只是本地专项，不等于 full integration、真实 OIDC/source/receiver/storage、
外部 WORM、retention/Legal Hold、跨区或生产接受。无 Vue/Chrome、MinIO/S3、连接器或 production 动作。
