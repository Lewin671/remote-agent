# 抗量子（后量子）安全状态 v4 与原地迁移设计草案

> **状态说明（阶段一设计草案，尚未接入产品代码）**：本文冻结 `remote-agent` 抗量子（后量子，`State v4`）改造的威胁边界、密码学原语、线上二进制与 Protobuf 格式、域隔离标签、配对消息序列、`peerwire` 密钥叠加、原地迁移状态机、防降级规则、私钥托管、体积与性能预算、测试向量及全仓依赖清单。在第二阶段实现并完成验收前，现行已上线行为仍以 [scope.md](scope.md)、[architecture.md](architecture.md)、[transport.md](transport.md) 和 [plan.md](plan.md) 为准。
>
> **本文写什么、不写什么**：本文只写抗量子改造相关的安全协议规格、迁移机制与受影响的工程接口，不重复现行 `v3` 业务信封、同步、终端与界面布局设计；第二阶段完成后，正式结论将并入上述四份主文档并移除本草案。

---

## 1. 威胁模型与明确边界

### 1.1 防护目标

本次改造面向**「外部网络攻击者 / 不可信中继 + 未来密码学相关量子计算机（CRQC）」**威胁模型，覆盖两类攻击：

1. **先截获后解密（HNDL）机密性**：防止中继或网络监听者留存密文并待未来量子计算机破解后解密，覆盖：
   - 账户内容时期密钥分发（`State.Grants`）及其保护的全部会话历史、终端流、图片、元数据与偏好设置；
   - 新设备配对过程传输密钥（`pair_key`）保护的 `PairingPayload` 与 `JoinerMeta`；
   - 设备间直连控制信令 `peerwire`（`DirectPolicy`、`TransportControl`、`Probe`）。
2. **外部 / 中继侧量子伪造**：防止拥有未来量子计算机的不可信中继或外部攻击者伪造信任根、成员变更或管理操作，覆盖：
   - 管理端或恢复码签发的持久化权威对象：`State`、`LeaseCertificate`、`RecoveryStatement`、`PairApproval`、`MachineReplacementProof`；
   - 配对过程中的活跃中间人攻击（包括无二维码 `c=` 参数的 **8 位手输配对码** 场景）；
   - 中继侧高危管理 RPC：`DeleteAccount`、管理端 `Login`、`GetRecoveryContext`、`CompleteRecovery`。

### 1.2 明确排除在外的边界（第二阶段写入 `docs/scope.md`）

- **「已被攻破的普通成员设备 + 量子计算机」不在本次防护范围内**：若攻击者已提取账户内某台普通成员设备的本地私钥（因而本就持有当前内容时期密钥），同时还拥有 CRQC 来伪造另一台普通成员的业务信封 `Origin`（Ed25519）签名或静态 X25519 密钥，本次**不**为此在热路径增加每条信封的 ML-DSA 签名或额外每会话 KEM 握手。该边界将在第二阶段明确写入 [scope.md](scope.md)，待 Go 标准库公开 `crypto/mldsa` 后再评估。

### 1.3 零变化热路径清单

以下路径保持**零字节、零指令变化**：

- 所有业务信封：`Command`、`Result`、`SessionMeta`、`MachineMeta`、`DeviceMeta`、`Prefs`、`SessionKey`、`Event`、`SessionSnapshot`、`Image`、`Notify`；
- 终端流：`TerminalInput`、`TerminalOutput`、`TerminalResize`、`TerminalHistory`；
- 业务信封二进制头 `devicesec.Header`（[shared/devicesec/envelope.go](../shared/devicesec/envelope.go)）与中继信封检查（[internal/server/services.go](../internal/server/services.go) 的 `checkEnvelope`）：`Header` 二进制版本号保持 `3` 不变，`Header.State`（32 B）直接绑定 `v4 State.Hash()`，`DerivePurposeKey`、`DeriveKey`、`Ciphertext.Origin`（Ed25519）与 Web `CryptoBatch` 热路径完全不变；
- WebPush / FCM 推送信封格式（仅网页 Service Worker 回退解开 `head` 状态的 `Grant` 时同步支持 `v4` 混合 HPKE）；
- 普通成员与 daemon 的 `Login`；
- 建账/注册时的 `RegisterDevice` `account_root_signature` 与设备自签；
- WebRTC DTLS 与外层 HTTPS / WSS TLS。

---

## 2. 密码学原语、恢复码派生与包依赖守卫

### 2.1 原语选型（禁止自写原语与自造 combiner）

| 用途 | 原语与库 | 关键尺寸 | 组合与实现约束 |
|---|---|---|---|
| 内容密钥 `Grants` 与配对临时 KEM | Go 1.26 标准库 `crypto/hpke.MLKEM768X25519()`（KEM ID `0x647a`，内部标准 X-Wing combiner）+ `hpke.HKDFSHA256()` + `hpke.AES256GCM()` | 组合公钥 `1216 B`（`1184 B ML-KEM-768 ek \|\| 32 B X25519 pub`）；封装 `enc` `1120 B`（`1088 B ML-KEM-768 ct \|\| 32 B X25519 ct`）；`Grant.Ciphertext` `48 B` | 解封装一律通过 `mlkem.NewDecapsulationKey768(seed64)` 与 `hpke.NewHybridPrivateKey(pq, xExchanger)` 组合壳提供的 `ecdh.KeyExchanger`；不自写 KEM combiner |
| 管理端与恢复码双签 | `crypto/ed25519` + `github.com/cloudflare/circl/sign/mldsa/mldsa65`（全仓仅引入此单一子包） | Ed25519 公钥 `32 B`、签名 `64 B`；ML-DSA-65 种子 `32 B`、公钥 `1952 B`、签名 `3309 B` | 验签为严格逻辑与 `ed25519.Verify && mldsa65.Verify`，任一缺失、长度不符或失败即返 `ErrUntrusted`；签名使用确定性模式 `SignTo(sk, msg, ctx, false, sig)`，配非空域隔离 `ctx`（$\le 255\text{ B}$）。普通客户端与 daemon **不生成** ML-DSA 私钥，仅验证 |
| PQ 公钥内容寻址哈希 | `crypto/sha256` | `32 B` | `PQPubHash(alg, rawPub) = SHA-256("ra4/pq-pub\x00" \|\| u32be(alg) \|\| u32be(len(rawPub)) \|\| rawPub)`；`AlgMLDSA65 = 1`（`1952 B`），`AlgMLKEM768 = 2`（`1184 B`），哈希前强制校验精确长度 |

### 2.2 恢复码格式与双私钥确定性派生

- **恢复码编码长度不变**：仍为 68 个 Crockford Base32 字符，解码载荷为 `10 B genesisPrefix (genesisHash[:10]) || 32 B masterSeed || 2 B SHA-256 校验和`。
- **`v4` 双签名私钥派生**：以恢复码自带的 `genesisPrefix[10]` 作为 HKDF `salt`（新设备离线仅凭 68 位恢复码、在调用 `GetRecoveryContext` 拿到完整创世状态前即可确定性算出两把公私钥）：
  - `rec_ed_seed = HKDF-SHA256(ikm = masterSeed[32], salt = genesisPrefix[10], info = "ra4/recovery-ed25519\x00", len = 32)` → `ed25519.NewKeyFromSeed(rec_ed_seed)`
  - `rec_mldsa_seed = HKDF-SHA256(ikm = masterSeed[32], salt = genesisPrefix[10], info = "ra4/recovery-mldsa65\x00", len = 32)` → `mldsa65.NewKeyFromSeed(&rec_mldsa_seed)`
- **能力版过渡期对未升级 `v3` 账户旧恢复码的处理**：
  - 既有 `v3` 账户的旧恢复码仍沿用 `ed25519.NewKeyFromSeed(masterSeed)`。
  - 新设备发起紧急恢复时，先按 `v4` HKDF 派生 `(rec_ed_pub, rec_mldsa_pub)` 并附双签调用 `GetRecoveryContext`；仅当服务端返回 `NotFound` 时回退尝试 `v3` 派生查询，且取回状态链后**强制断言 `head.Core.Version == 3`**（若 `head.Core.Version >= 4` 必须拒绝回退，严防降级）。

### 2.3 包边界与守卫测试架构

1. **`shared/` 与 `shared/deps_test.go`（零修改）**：
   - `shared/devicesec` **不引入** `crypto/hpke`、`crypto/mlkem` 或 `circl`，`shared/deps_test.go` 保持 100% 不动。
   - HPKE 沿用既有 `HPKESender` / `HPKERecipient` 接口注入（由外层适配器按版本分派 `v3 DHKEM(X25519)` 与 `v4 MLKEM768X25519`）。
   - ML-DSA-65 验签通过注入接口/函数 `type PQVerifyFunc func(alg uint32, pub, msg []byte, ctx string, sig []byte) bool` 接入（未注入或算法/长度非法时 fail-closed 返回 `false`）。将来 Go 标准库公开 `crypto/mldsa` 后，只需原地替换外层适配器即可移除 `circl`。
2. **`clientcore/` 与 `clientcore/app/deps_test.go`（受控网关设计，需审查确认）**：
   - **现状与冲突**：`clientcore/app/deps_test.go` 当前在 `isNeverInCoreClosure` 中禁止 `crypto/hpke`，并在 `core.wasm` 闭包检查中拦截任何传递引用 `time`、`crypto/rand`、`math/rand/v2` 的非网关包；而 Go 1.26 标准库 `crypto/hpke` 传递引用 `crypto/ecdh`（含 `math/rand/v2`）与 `crypto/mlkem`（FIPS DRBG 熵源含 `time`），`circl/sign/mldsa/mldsa65` 引用 `crypto/rand`。
   - **最小受控隔离方案（不削弱 sans-IO 确定性守卫）**：
     - 所有消耗随机源或访问壳私钥的运算（`mlkem.GenerateKey768`、`hpke.NewSender`、`hpke.NewRecipient` + `hpke.NewHybridPrivateKey`、设备槽 `mldsa65.SignTo`）**不进入 sans-IO 核心逻辑**，统一留在壳执行器适配层 `clientcore/corebind`（Android/iOS 原生）与 `clientcore/cmd/corewasm`（Web WASM 壳辅助导出函数，由 TS `security-store-v4.ts` 调用）。
     - 新增极简受控网关包 `clientcore/pqverify`，仅向 sans-IO `clientcore/security` 暴露**纯确定性**函数：`VerifyMLDSA65`（验签）与基于恢复码 32B 种子的 `RecoveryMLDSA65PublicFromSeed` / `RecoveryMLDSA65SignDeterministic`（`randomized = false`，零随机源调用）。
     - 在 `clientcore/app/deps_test.go` 中参照既有 `ed25519Gateways` 模式登记 `clientcore/pqverify` 与壳执行器入口网关，并在 AST `disallowedCalls` 中**显式禁止** sans-IO 包调用 `mldsa65.GenerateKey`、`mlkem.GenerateKey768`、`hpke.NewSender`、`hpke.NewRecipient` 等非确定性接口。

---

## 3. 线上二进制与 Protobuf 格式规范

本次发布为能力版，**不提升 `RelayVersion`（保持 `17`）和 `PeerVersion`（保持 `18`）**。二进制编码沿用 [shared/devicesec/codec.go](../shared/devicesec/codec.go) 的大端 `Encoder` / `decoder`（`str` / `lp` 均为 `u32be(len) || bytes`，`raw32` 为定长 32 字节）。

### 3.1 `v4 Core` 二进制布局（`StateVersionV4 = 4`）

```
CoreV4 :=
  u32(4)
  str(Account)
  raw32(Domain)
  u64(Epoch)
  raw32(Parent)              // Epoch == 1 时必须全 0；否则等于上一跳 State.Hash()
  u64(IssuedAt)
  u64(ContentEpoch)
  str(AuthorityID)           // 必须出现在 Members 中且 Kind == Client
  raw32(AuthorityPQHash)     // PQPubHash(AlgMLDSA65, authority_mldsa_pub)，必须非全 0
  raw32(RecoveryEd)          // 必须非全 0
  raw32(RecoveryPQHash)      // PQPubHash(AlgMLDSA65, recovery_mldsa_pub)，必须非全 0
  u32(len(Members))          // 1 <= N <= 128，按 Member.ID 严格字典序递增、无重复
    repeat N:
      str(ID)
      u32(Kind)              // Machine = 1, Client = 2
      raw32(EdPublic)        // 满足 devicesec.ID(EdPublic) == ID
      raw32(XPublic)         // 必须非全 0
      raw32(MLKemPubHash)    // PQPubHash(AlgMLKEM768, member_mlkem_pub)，必须非全 0
  u32(len(Removed))          // 严格递增、无重复、与 Members 不相交
    repeat M:
      str(removedID)
```

- `CoreV4.Hash() = SHA-256("ra4/state-core\x00" || CoreV4.MarshalBinary())`。

### 3.2 `GrantsHash`（RFC 6962 二叉 Merkle 树）与 `v4 State` 三态裁剪编码

**设计动机**：HPKE Base 模式不认证发送方，状态上管理端的双签是证明某条 `Grant` 确由管理端封装（而非被不可信中继替换为假内容密钥）的唯一凭证。采用无填充 RFC 6962 §2.1 二叉 Merkle 树（$1 \le N \le 128$，最大深度 $\lceil \log_2 128 \rceil = 7$，单条包含证明至多 $7 \times 32 = 224\text{ B}$），可同时支持：

- **全量上传**（`GrantsFull`，0 额外证明字节）：管理端/恢复端提交中继时携带全部 $N$ 条 `Grant`；
- **单设备自裁剪交付**（`GrantsSingle`，1 条自设备 `Grant` + $\le 224\text{ B}$ 兄弟证明）：中继通过 `GetSecurityStates` / `PutSecurityStateResponse.Head` 与管理端通过 `PairingPayload` 交付给成员设备时只带本设备 `Grant`，**同时密码学绑定至管理端签名的 `GrantsHash`**，彻底杜绝中继掉包；
- **零携带历史状态**（`GrantsOmitted`，0 条 `Grant`、0 证明字节）：用于 `GetRecoveryContext` 全部历史状态、以及接收设备不在 `Core.Members` 内的历史状态与配对历史链。

**Merkle 树定义**（叶子按 `Core.Members` 相同排序索引 $i \in [0, N)$）：

- 单条 `v4 Grant`：`Device string`、`Enc [1120]byte`、`Ciphertext [48]byte`。
- 叶子哈希：`LeafHash(i, N, g) = SHA-256("ra4/grant-leaf\x00" || u32be(i) || u32be(N) || str(g.Device) || lp(g.Enc) || lp(g.Ciphertext))`。
- 树哈希 `MTH(L[0:m])`：
  - $m = 1$：`L[0]`；
  - $m > 1$：取严格小于 $m$ 的最大 2 的幂 $k$（$1 \le k < m$），`MTH(L[0:m]) = SHA-256("ra4/grant-node\x00" || MTH(L[0:k]) || MTH(L[k:m]))`。
- 给定 $(i, N)$，每层分割点 $k$ 与左右方向完全由 $(i, N)$ 唯一决定，无需额外方向位，不存在奇节点复制二义性。

**`v4 State` 二进制布局**：

```
StateV4 :=
  u32(4)
  lp(coreBytes)              // 上限 MaxStateBytes
  lp(PrevSecret)             // 0 B 或 60 B（非恢复内容轮换必填 60 B；永不裁剪，保障历史密钥回溯）
  raw32(GrantsHash)          // 上述 Merkle 根，必须非全 0
  u8(GrantsMode)             // 0 = GrantsFull, 1 = GrantsOmitted, 2 = GrantsSingle
  switch GrantsMode:
    case 0 (GrantsFull):
      u32(N)                 // 必须等于 len(Core.Members) 且按序一一对应
        repeat N:
          str(Device)
          lp(Enc)            // 固定 1120 B
          lp(Ciphertext)     // 固定 48 B
    case 1 (GrantsOmitted):
      (0 bytes)
    case 2 (GrantsSingle):
      str(Device)            // 必须存在于 Core.Members 中（索引 i）
      lp(Enc)                // 固定 1120 B
      lp(Ciphertext)         // 固定 48 B
      u32(proofLen)          // 必须等于 expectedProofLen(i, N) <= 7
        repeat proofLen:
          raw32(siblingHash)
  lp(EdSignature)            // 固定 64 B
  lp(PQSignature)            // 固定 3309 B
```

- **解析即校验（`ParseState`）**：
  - `GrantsFull`：重算全树 Merkle 根，必须等于 `GrantsHash`；
  - `GrantsSingle`：查索引 $i$，校验 `proofLen == expectedProofLen(i, N)` 并重算根等于 `GrantsHash`；
  - 中继写入口（`PinSecurityDomain`、`PutSecurityState`、`SubmitRecovery`）强制要求 `GrantsMode == GrantsFull`，服务端落盘全量 `State`，对外读出口按调用方调用 `State.PruneGrantsFor(callerDeviceID)` 返回 `GrantsSingle` 或 `GrantsOmitted`。
- **签名与 `State.Hash()` 跨裁剪形态恒等性**：
  - `StateSigningBytesV4(coreHash, prevSecret, grantsHash) = "ra4/state-sig\x00" || coreHash[32] || lp(prevSecret) || grantsHash[32]`
  - 双签：Ed25519 签 `StateSigningBytesV4`，ML-DSA-65 签同一 `StateSigningBytesV4`（`ctx = "ra4/state"`）。
  - `StateV4.Hash() = SHA-256("ra4/state-hash\x00" || coreBytes || lp(prevSecret) || grantsHash[32] || lp(EdSignature) || lp(PQSignature))`。
  - 同一状态在 `GrantsFull` / `GrantsSingle` / `GrantsOmitted` 三种形态下 **`State.Hash()` 逐字节恒等**，不破坏 `Pin.VerifyGenesis`、`Core.Parent` 哈希链、`CheckExtension` 与分叉冲突 fail-stop 规则。

### 3.3 内容寻址表 `pq_public_keys`

- 存储主键为 32 B `hash = PQPubHash(alg, public_key)`，行记录 `(hash, alg, public_key)`；入库前必校验 `alg`、`len(public_key)`、密码学解析合法性（`mlkem.NewEncapsulationKey768` / `mldsa65.PublicKey.UnmarshalBinary`）与哈希一致。
- 同步按需携带规则：
  - **所有验链端**（中继、daemon、所有客户端）只需链上出现过的**管理端 `ML-DSA-65` 公钥**（整条链去重通常仅 1–2 把，共 `1.95–3.9 KB`）。
  - **状态签发端**（管理端请求 `GetSecurityStates(include_member_pq_keys=true)`，或恢复候选端调用 `GetRecoveryContext`）额外获取当前 `head` 存活成员的 **`ML-KEM-768` 封装公钥**（每台 `1184 B`），使用前逐一核对 `PQPubHash(AlgMLKEM768, pub) == member.MLKemPubHash`。
  - **恢复码 `ML-DSA-65` 公钥（`1952 B`）**平时只以 32 B `RecoveryPQHash` 存于 `Core`，不常驻 `pq_public_keys`；仅在发起恢复时由持码方派生并随 `GetRecoveryContextRequest` 与 `v4 RecoveryStatement` 提交核验。

### 3.4 `v4 LeaseCertificate` 二进制布局

```
LeaseV4 :=
  u32(4)
  str(Account)
  raw32(Domain)
  raw32(Head)                // 对应 v4 State.Hash()
  u64(IssuedAt)
  u64(NotAfter)              // 0 < NotAfter - IssuedAt <= MaxLeaseTTL (72h)
  lp(EdSignature)            // 64 B
  lp(PQSignature)            // 3309 B
```

- 总长约 `3,489 B`。
- `LeaseSigningBytesV4 = "ra4/lease-sig\x00" || str(Account) || Domain[32] || Head[32] || u64(IssuedAt) || u64(NotAfter)`，ML-DSA `ctx = "ra4/lease"`。
- 版本强绑定：`v4` 状态只认 `v4` 租约，`v3` 状态只认 `v3` 租约。

### 3.5 `v4 RecoveryStatement` 二进制布局

```
RecoveryStatementV4 :=
  u32(4)
  str(Account)
  raw32(Domain)
  raw32(Genesis)
  u64(FromEpoch)
  raw32(FromState)
  raw32(TargetCore)
  str(NewAuthority)
  raw32(NewAuthorityPQHash)  // 必须等于 target.Core.AuthorityPQHash
  raw32(Nonce)
  u64(IssuedAt)
  raw32(SignerEd)            // 必须等于 prev.Core.RecoveryEd
  lp(SignerPQ)               // 1952 B，必须满足 PQPubHash(AlgMLDSA65, SignerPQ) == prev.Core.RecoveryPQHash
  lp(EdSignature)            // 64 B
  lp(PQSignature)            // 3309 B
```

- 总长约 `5,520 B`。
- `RecoverySigningBytesV4` 以 `"ra4/recovery-sig\x00"` 绑定除两枚签名外的全部字段（对 `SignerPQ` 绑定其 `PQPubHash`），ML-DSA `ctx = "ra4/recovery"`。

### 3.6 `PairApproval` 与 `MachineReplacementProof` 双签

- **`PairApproval`**：原序列化字节保持不变；当账户 `head.Core.Version == 4` 时，`ApprovePairingRequest`、`PairingPayload`、`RegisterDeviceRequest` 必须同时携带 `approval_pq_signature`（`3309 B`）。Ed25519 签既有 `PairApprovalContext || approval_bytes`，ML-DSA-65 签 `"ra4/pair-approval\x00" || approval_bytes`（`ctx = "ra4/pair-approval"`），验签公钥必须满足 `PQPubHash(AlgMLDSA65, authPQPub) == head.Core.AuthorityPQHash`。
- **`MachineReplacementProof`**（`proto/remoteagent/v1/local.proto`）：新增 `bytes pq_signature = 3;`（`3309 B`）。若替换状态处于 `v4` 时期（`replacedState.Core.Version == 4`），必须双签（ML-DSA 签 `"ra4/machine-replacement\x00" || approval_bytes`，`ctx = "ra4/replacement"`）；历史 `v3` 时期签发的旧替换证明按 `v3` 单签校验，保证升级前电脑归档可继续追溯。

### 3.7 Protobuf Additive 扩展清单（`Relay-Impact: additive`）

以下全部为可选新增字段或新增 RPC，不修改、不删除既有字段号与线型：

| 文件 | 消息 / 服务 | 新增字段与精确编号 | 用途与校验规则 |
|---|---|---|---|
| `proto/remoteagent/v1/relay.proto` | `RegisterDeviceRequest` | `bytes approval_pq_signature = 8;`<br>`bytes device_mlkem_public_key = 9;`<br>`bytes device_pq_signature = 10;`<br>`repeated bytes pq_public_keys = 11;` | `v4` 注册携带双签批准与设备 PQ 公钥绑定；建账首设备可携带管理端 ML-DSA 公钥与 ML-KEM 公钥 |
| `relay.proto` | `LoginRequest` | `bytes pq_signature = 5;` | 当 `head.Core.Version == 4` 且 `device_id == head.Core.AuthorityID` 时必填（`3309 B`）；普通成员与 daemon 登录不填 |
| `relay.proto` | `CreatePairingRequest` | `bytes initiator_kem_public = 2;` | `v4` 配对为 `1216 B` 临时 `MLKEM768-X25519` 公钥；`v3` 为空 |
| `relay.proto` | `PeekPairingResponse` | `bytes initiator_kem_public = 3;` | 向加入端透传 `1216 B` 临时公钥 |
| `relay.proto` | `JoinPairingRequest` | `bytes kem_enc = 7;`<br>`bytes joiner_nonce = 8;`<br>`bytes device_mlkem_public_key = 9;`<br>`bytes device_pq_signature = 10;` | `v4` 配对加入端提交 `1120 B` 密文、`32 B` $r_J$、`1184 B` 长期 ML-KEM 公钥及 `64 B` Ed25519 自签绑定 |
| `relay.proto` | `GetPairingResponse` | `bytes kem_enc = 11;`<br>`bytes joiner_nonce = 12;`<br>`bytes device_mlkem_public_key = 13;`<br>`bytes device_pq_signature = 14;`<br>`bytes initiator_nonce = 15;`<br>`bytes initiator_kem_public = 16;` | 轮询返回 `v4` 配对各阶段载荷 |
| `relay.proto` | `RevealPairingRequest` | `bytes initiator_nonce = 4;` | `v4` 发起端在 `JOINED` 锁定后揭示 `32 B` $r_I$ |
| `relay.proto` | `ApprovePairingRequest` | `bytes approval_pq_signature = 5;` | `v4` 账户审批的 `3309 B` ML-DSA 签名 |
| `relay.proto` | `ClientService` | `rpc PutDevicePQKeys(PutDevicePQKeysRequest) returns (PutDevicePQKeysResponse);` | 已登录成员幂等上报 `mlkem_public_key`（`1184 B`）、可选 `mldsa_public_key`（`0` 或 `1952 B`）与 `64 B` `pq_binding_signature` |
| `relay.proto` | `Device` | `bytes mlkem_public_key = 7;`<br>`bytes mldsa_public_key = 8;`<br>`bytes pq_binding_signature = 9;` | `ListDevices` 返回成员已上报 PQ 公钥及 Ed25519 自签绑定，供管理端独立验签核对就绪态与交接目标 |
| `relay.proto` | `PinSecurityDomainRequest` | `repeated bytes pq_public_keys = 2;` | `v4` 创世上链携带管理端 ML-DSA 与 ML-KEM 公钥 |
| `relay.proto` | `PutSecurityStateRequest` | `repeated bytes pq_public_keys = 3;` | 状态变更携带新引入的原始 PQ 公钥（如 `v3→v4` 升级、配对、交接） |
| `relay.proto` | `GetSecurityStatesRequest` / `Response` | 请求：`bool include_member_pq_keys = 3;`<br>响应：`repeated bytes pq_public_keys = 6;` | 默认返回链上管理端 ML-DSA 公钥；`include_member_pq_keys=true` 另返当前存活成员 ML-KEM 公钥 |
| `relay.proto` | `GetRecoveryContextRequest` / `Response` | 请求：`bytes recovery_pq_public_key = 5;`<br>`bytes pq_signature = 6;`<br>响应：`repeated bytes pq_public_keys = 7;` | `v4` 账户按恢复码或 `recovery_id` 查询均强校验双签；响应返回管理端 ML-DSA 与存活成员 ML-KEM 公钥 |
| `relay.proto` | `SubmitRecoveryRequest` | `repeated bytes pq_public_keys = 3;` | 携带新管理端 ML-DSA 与 ML-KEM 公钥 |
| `relay.proto` | `CompleteRecoveryRequest` | `bytes pq_signature = 3;` | 目标状态为 `v4` 时候选新管理端必填 `3309 B` ML-DSA 签名 |
| `relay.proto` | `DeleteAccountRequest` | `bytes pq_signature = 4;` | `head.Core.Version == 4` 时管理端必填 `3309 B` ML-DSA 签名 |
| `proto/remoteagent/v1/remote.proto` | `PairingPayload` | `bytes approval_pq_signature = 8;`<br>`repeated bytes pq_public_keys = 9;` | 加密配对包内携带双签批准与链上去重 PQ 公钥 |
| `remote.proto` | `DeviceMeta` | `bytes handoff_recovery_pq_hash = 5;` | 交接候选端在端到端加密 `DeviceMeta` 中声明新恢复码的 32 B ML-DSA 公钥哈希 |
| `proto/remoteagent/v1/local.proto` | `MachineReplacementProof` | `bytes pq_signature = 3;` | `v4` 时期电脑替换证明的 `3309 B` ML-DSA 签名 |

---

## 4. 完整域隔离标签总表

所有新建 `v4` 域隔离前缀统一以 `"ra4/"` 开头并以 `\x00` 结尾；所有 ML-DSA-65 `ctx` 均不含 `\x00` 且长度 $\le 255$ 字节（严格满足 FIPS 204 约束），相互不重名、无前缀歧义。

| 场景 | 哈希 / HKDF / 签名消息前缀 | ML-DSA `ctx` | 绑定输入字段 | 防护意义 |
|---|---|---|---|---|
| PQ 公钥内容寻址 | `"ra4/pq-pub\x00"` | — | `u32(alg) \|\| u32(len(pub)) \|\| pub` | 防跨算法公钥哈希碰撞 |
| 成员 PQ 公钥上报绑定 | `"ra4/pq-bind\x00"` | —（Ed25519 自签） | `str(account) \|\| str(device) \|\| edPub[32] \|\| xPub[32] \|\| lp(mlkemPub) \|\| lp(mldsaPub)` | 防不可信中继在迁移或交接前伪造/调换成员公钥 |
| `v4 Core` 哈希 | `"ra4/state-core\x00"` | — | `CoreV4.MarshalBinary()` | 与 `v3` Core 哈希空间完全隔离 |
| `Grants` 叶子哈希 | `"ra4/grant-leaf\x00"` | — | `u32(i) \|\| u32(N) \|\| str(Device) \|\| lp(Enc) \|\| lp(Ciphertext)` | 绑定叶子位置与成员总数，防第二原像 |
| `Grants` 内部节点哈希 | `"ra4/grant-node\x00"` | — | `left[32] \|\| right[32]` | 与叶子节点前缀分离 |
| `v4 State` 签名输入 | `"ra4/state-sig\x00"` | `"ra4/state"` | `coreHash[32] \|\| lp(prevSecret) \|\| grantsHash[32]` | 绑定完整 Core、旧密钥回溯与全部 Grants Merkle 根 |
| `v4 State` 哈希 | `"ra4/state-hash\x00"` | — | `coreBytes \|\| lp(prevSecret) \|\| grantsHash[32] \|\| lp(edSig) \|\| lp(pqSig)` | 与 `GrantsMode` 无关，三态恒等 |
| `v4 Grant` HPKE `info` | `"ra4/grant-info\x00"` | — | `u32(0x647a) \|\| str(account) \|\| domain[32] \|\| coreHash[32] \|\| str(memberID)` | 绑定算法、账户、域、状态 Core 与接收设备 |
| `v4 Grant` HPKE `aad` | `"ra4/grant-aad\x00"` | — | `str(account) \|\| domain[32] \|\| coreHash[32] \|\| u64(epoch) \|\| u64(contentEpoch) \|\| str(memberID)` | 防止跨时期或跨成员移植 Grant 密文 |
| `v4 Lease` 签名 | `"ra4/lease-sig\x00"` | `"ra4/lease"` | `str(account) \|\| domain[32] \|\| head[32] \|\| u64(issuedAt) \|\| u64(notAfter)` | 防跨对象签名重放与租约版本降级 |
| `v4` 恢复 Ed 种子派生 | `"ra4/recovery-ed25519\x00"` | — | HKDF `ikm=masterSeed`, `salt=genesisPrefix[10]` | 从同一 32 B 恢复码独立派生 Ed25519 私钥 |
| `v4` 恢复 ML-DSA 种子派生 | `"ra4/recovery-mldsa65\x00"` | — | HKDF `ikm=masterSeed`, `salt=genesisPrefix[10]` | 与 Ed25519 种子密钥独立 |
| `v4 RecoveryStatement` | `"ra4/recovery-sig\x00"` | `"ra4/recovery"` | 全声明字段（含 `NewAuthorityPQHash`, `SignerEd`, `PQPubHash(SignerPQ)`） | 防恢复声明篡改与剥离 PQ 签名 |
| `v4 GetRecoveryContext` | `"ra4/recovery-context\x00"` | `"ra4/recovery-ctx"` | `challenge[32] \|\| recoveryEd[32] \|\| recoveryPQHash[32] \|\| str(recoveryID)` | Ed25519 签既有 `ra3/recovery-context\x00` 兼容校验框架，ML-DSA 签 `ra4/recovery-context\x00` 并由服务端对 `v4` 账户强制双验 |
| `v4 CompleteRecovery` | `"ra4/recovery-complete\x00"` | `"ra4/recovery-done"` | `str(account) \|\| str(recoveryID) \|\| targetHeadHash[32]` | 防止未授权方抢先完成 `v4` 恢复 |
| `v4` 配对信任描述符 | `"ra4/pair-trust\x00"` | — | `u32(4) \|\| str(account) \|\| domain[32] \|\| genesis[32] \|\| str(approverID)` | 显式声明 `v4` 配对，防降级到 `v3` 配对 |
| `v4` 配对承诺 `commit_I` | `"ra4/pair-commit\x00"` | — | `lp(pk_I[1216]) \|\| lp(trust) \|\| r_I[32]` | 在 $r_J$ 公布前绑定 `pk_I`、`trust` 与 $r_I$ |
| `v4` 配对 KEM `info` / 导出 | `"ra4/pair-kem\x00"` / `"ra4/pair-kem-ss\x00"` | — | `info = "ra4/pair-kem\x00" \|\| str(pairingID)`，`Export("ra4/pair-kem-ss\x00", 32)` | 将混合 KEM 共享秘密绑定至单次 `pairingID` |
| `v4` 配对转录本 | `"ra4/pair-transcript\x00"` | — | `str(pairingID) \|\| commit_I[32] \|\| lp(pk_I) \|\| lp(enc) \|\| r_I[32] \|\| r_J[32] \|\| ed_J[32] \|\| x_J[32] \|\| lp(mlkem_J) \|\| u32(kind_J) \|\| lp(trust)` | 绑定配对全部公开参数、双随机数与长期公钥 |
| `v4` 配对 SAS | `"ra4/pair-sas\x00"` | — | HKDF `ikm = r_I \|\| r_J`, `salt = transcript[32]`, `len = 4` | **只由 $r_I, r_J$ 与转录本派生**，满足 Vaudenay 抗量子 MITM 归约 |
| `v4` 配对传输密钥 | `"ra4/pair-key\x00"` | — | HKDF `ikm = kem_ss \|\| r_I \|\| r_J`, `salt = transcript[32]`, `len = 32` | 叠加混合 KEM 秘密保护 `PairingPayload` 机密性 |
| `v4 PairApproval` | `"ra4/pair-approval\x00"` | `"ra4/pair-approval"` | `approval_bytes` | 管理端双签批准新成员 |
| `v4 MachineReplacement` | `"ra4/machine-replacement\x00"` | `"ra4/replacement"` | `approval_bytes` | 管理端双签电脑归档替换证明 |
| `v4` 管理端 `Login` | `"ra4/login\x00"` | `"ra4/login"` | `str(account) \|\| str(deviceID) \|\| headHash[32] \|\| challenge[32]` | Ed25519 签既有 `LoginContext \|\| challenge`，ML-DSA 签 `ra4/login\x00...`，`v4` 管理端双签强校验，防止量子攻击者接管管理端登录令牌 |
| `v4 DeleteAccount` | `"ra4/account-delete\x00"` | `"ra4/account-delete"` | `str(account) \|\| stateHash[32] \|\| challenge[32]` | 防止量子攻击者伪造删号请求 |
| `v4 peerwire` 时期 PSK | `"ra4/peer-psk\x00"` | — | HKDF `ikm = content_secret[32]`, `salt = domain[32]`, `info = "ra4/peer-psk\x00" \|\| head[32]`, `len = 32` | 为直连控制帧叠加抗量子时期共享秘密 |
| `v4 peerwire` 帧密钥 | `"ra4/peer-key\x00"` | — | HKDF `ikm = ss_x25519[32] \|\| psk_epoch[32]`, `salt = domain[32]`, `info = "ra4/peer-key\x00" \|\| head[32] \|\| str(sender) \|\| str(recipient)` | 叠加而非替代静态 X25519 |

---

## 5. 配对混合 KEM 与 SAS 消息序列

### 5.1 能力版过渡期版本分派

- 若账户当前 `head.Core.Version == 3`：管理端发起既有 `v3` 配对；已升级的加入端注册成功后立即后台自动上报 `PutDevicePQKeys`。
- 若账户当前 `head.Core.Version == 4`：管理端发起 `v4` 混合 KEM 配对，中继对 `CreatePairing` 携带 `initiator_kem_public`（`1216 B`）的会话强制要求 `v4` `JoinPairing`（缺少 `kem_enc` / `joiner_nonce` / `device_mlkem_public_key` / `device_pq_signature` 一律拒绝并提示升级待加入端）。

### 5.2 `v4` 配对消息序列

```mermaid
sequenceDiagram
    participant I as "管理端 I (Initiator)"
    participant R as "不可信中继 Relay"
    participant J as "新设备 J (Joiner)"

    Note over I: 生成临时 (sk_I, pk_I[1216B]) 与 r_I[32B]<br/>trust = PairTrustDescriptorV4(pin, selfID)<br/>commit_I = H("ra4/pair-commit\0" || pk_I || trust || r_I)
    I->>R: CreatePairing(commit_I, pk_I)
    R-->>I: pairing_id, 8 位 code, expires_ms

    Note over I,J: 用户扫二维码(含 c=commit_I) 或手输 8 位 code(无 c=)
    J->>R: PeekPairing(code)
    R-->>J: pairing_id, commit_I, pk_I
    Note over J: 若有 c= 立即校验 commit_I == c<br/>生成长期 (ed_J, x_J, mlkem_J) 与 r_J[32B]<br/>HPKE.NewSender(pk_I) -> (enc[1120B], kem_ss[32B])<br/>签 pq_bind_sig_J
    J->>R: JoinPairing(code, enc, r_J, kind_J, ed_J, x_J, mlkem_J, pq_bind_sig_J)
    Note over R: 校验 pq_bind_sig_J，锁定 JOINED(冻结 enc 与 r_J)
    R-->>J: pairing_id, commit_I, candidate_token

    I->>R: GetPairing(pairing_id)
    R-->>I: JOINED(enc, r_J, kind_J, ed_J, x_J, mlkem_J, pq_bind_sig_J)
    Note over I: 校验 pq_bind_sig_J；解封装 enc 得 kem_ss<br/>计算 transcript, SAS(r_I||r_J), pair_key(kem_ss||r_I||r_J)
    I->>R: RevealPairing(pairing_id, trust, r_I)
    Note over R: 核验 H(pk_I, trust, r_I) == commit_I，置 REVEALED

    J->>R: GetPairing(pairing_id, candidate_token)
    R-->>J: REVEALED(trust, r_I)
    Note over J: 独立重算并校验 H(pk_I, trust, r_I) == commit_I<br/>计算 transcript, SAS(r_I||r_J), pair_key(kem_ss||r_I||r_J)
    Note over I,J: 人工比对 4 个 Emoji SAS（先 J 确认，再 I 允许）

    I->>R: PutSecurityState(新 v4 State[GrantsFull], v4 Lease, pq_public_keys)
    I->>R: ApprovePairing(pairing_id, Enc(pair_key, PairingPayload[Pruned]), PairApproval, edSig, pqSig)
    J->>R: GetPairing(pairing_id, candidate_token)
    R-->>J: APPROVED(Payload)
    Note over J: 解密 Payload，全量验链，双签验 PairApproval<br/>自检 head 中本设备 MLKemPubHash == PQPubHash(mlkem_J)
    J->>R: RegisterDevice(Registration, Approval, edSig, pqSig, mlkem_J, pq_bind_sig_J)
```

### 5.3 8 位手输码（无二维码 `c=`）场景的抗量子安全性论证

当用户手动输入 8 位数字配对码时，$J$ 没有带外 `commit_I` 校验值。假设拥有无限量子算力的恶意中继试图对 $I$ 与 $J$ 实施活跃中间人攻击（向 $J$ 冒充管理端替换 `pk_I -> pk_M`，向 $I$ 冒充加入端发送 `enc'` 与 $r'_J$）：

1. **对 $J$ 一侧**：中继无法为 $I$ 的原始 `commit_I` 构造包含 `pk_M` 的原像，因此必须在 $J$ 调用 `JoinPairing` 提交 $r_J$ **之前**，在 `PeekPairing` 响应中向 $J$ 提交自己选定的 `commit_M = H(pk_M, trust_M, r_M)`（从而提前固定 $r_M$）。此后诚实的 $J$ 均匀随机采样 `256 bit` $r_J$，确定 `SAS_J = HKDF(r_M || r_J, transcript_J)`。
2. **对 $I$ 一侧**：中继在 `JoinPairing` 时必须提交 $r'_J$，中继的 `JOINED` 状态锁定之后诚实的 $I$ 才揭示 `256 bit` $r_I$，确定 `SAS_I = HKDF(r_I || r'_J, transcript_I)`。
3. **碰撞概率上界**：因为 `pk_I != pk_M` 且 `commit_I != commit_M`，必有 `transcript_I != transcript_J`；且两侧的随机输入（$r_J$ 与 $r_I$）均在对手承诺锁定后才独立生成。由于每次配对仅允许单次 `JoinPairing` 锁定且 5 分钟失效，即使攻击者拥有 CRQC，也无法在线下重采样对齐已锁定的两侧承诺，单次在线会话撞中 4 个 256 表 emoji（32 bit）令 `SAS_I == SAS_J` 的成功概率严格上界为 **$2^{-32}$（约 42.9 亿分之一）**。
4. **被动窃听防护**：未发动 MITM 的被动窃听者（即便持有 CRQC）无法破解 `MLKEM768-X25519` 得到 `kem_ss`，因此无法计算 `pair_key` 解密 `PairingPayload` 与 `JoinerMeta`。

---

## 6. `peerwire` KDF 叠加决策与理由

### 6.1 二选一结论

**选择：只叠加当前内容时期密钥派生的 `psk_epoch`（`ss_x25519 || psk_epoch`），去掉对对方静态 ML-KEM 公钥的额外封装。**

### 6.2 决策理由

1. **与既定威胁范围严格对齐**：账户在 `v4` 下的内容时期密钥 `content_secret` 已由 `MLKEM768-X25519` 保护在 `State.Grants` 中。外部攻击者与不可信中继即便拥有未来 CRQC 也无法获得 `content_secret`，因此将 `psk_epoch` 混入 `peerwire` KDF 后，即可完整阻断中继/外部量子攻击者窃听或伪造 `DirectPolicy`、`TransportControl` 与反向 `Probe`。
2. **不为一类已排除的威胁引入额外复杂度**：对对方静态 ML-KEM 公钥做额外封装，唯一多防的场景是「已被攻破且持有 `content_secret` 的同账户普通成员 + CRQC 假冒其他成员发直连控制帧」；该威胁已由第 1.2 节明确排除（且该攻击者在业务层本就持有全部内容时期密钥）。
3. **直连热路径零膨胀**：不增加 `1120 B` 明文 KEM 密文传输，不修改 `shared/peerwire` 帧线型与 `TransportSignal`，不在 `clientcore/transport/Coordinator` 中新增异步 ML-KEM 解封装状态机，直连建链字节与延迟开销为 **0**。
4. **叠加而非替代（保留经典成员对隔离）**：静态 X25519 共享秘密 `ss_x25519` 仍在 IKM 中参与派生；没有量子计算机的其他同账户普通成员虽可算出 `psk_epoch`，但不知道目标设备对的 X25519 私钥，仍无法解密或伪造该设备对之间的直连控制帧。

### 6.3 精确 KDF 公式与文档同步

- `head.Core.Version == 3`：保持既有 `peerwire.DeriveKey(ss_x25519, domain, head, sender, recipient)`（标签 `"ra3/peer-key\x00"`）。
- `head.Core.Version == 4`：
  1. `psk_epoch = HKDF-SHA256(ikm = content_secret[32], salt = domain[32], info = "ra4/peer-psk\x00" || head[32], len = 32)`（随 `head` 切换派生并缓存在 `deviceauth.Endpoint` 与 `clientcore/transport.Coordinator` 中）；
  2. `peer_key = HKDF-SHA256(ikm = ss_x25519[32] || psk_epoch[32], salt = domain[32], info = "ra4/peer-key\x00" || head[32] || str(sender) || str(recipient), len = 32)`（`ss_x25519` 全 0 或 `psk_epoch` 缺失均拒绝）。
- **第二阶段同步改写 [transport.md](transport.md) 第 318 行**：将「不用共享内容密钥」改写为「在设备对静态 X25519 共享秘密之上**叠加而非替代**由当前内容时期密钥绑定 `head` 派生的 `psk_epoch`，既保留普通成员间的经典设备对隔离，又阻止不可信中继与外部攻击者借未来量子计算机解密或伪造直连控制帧」。

---

## 7. 原地迁移状态机、自检与启动增量验链

### 7.1 存储原地向前兼容扩展（禁止清库或要求重新配对）

| 存储位置 | 扩展方式 | 兼容说明 |
|---|---|---|
| 中继 SQLite（`internal/server/store.go`） | 新增 `pq_public_keys(hash BLOB PRIMARY KEY, alg INTEGER NOT NULL, public_key BLOB NOT NULL)` 与 `device_pq_keys(account_id TEXT, device_id TEXT, mlkem_pub BLOB NOT NULL, mldsa_pub BLOB, binding_sig BLOB NOT NULL, updated_ms INTEGER NOT NULL, PRIMARY KEY(account_id, device_id))` | 启动 `seedSecurityChains` 同时识别 `v3` / `v4` 链；旧表结构与历史数据原样保留 |
| Daemon SQLite（`internal/deviceauth/endpoint.go` `security-v4.db`） | `storageVersion` 保持 `1`；启动 `CREATE TABLE IF NOT EXISTS pq_public_keys (...)` 与 `device_pq_keys(id INTEGER PRIMARY KEY CHECK(id=1), mlkem_seed BLOB NOT NULL, mlkem_pub BLOB NOT NULL, binding_uploaded_head BLOB)` | 旧库首次打开原地建表并生成 `64 B` `mlkem_seed`；保留全部 `states`、`accepted` 命令去重日志、`floor_ms` 与 `content_keys` |
| `clientcore` 持久化记录（`clientcore/security/store_codec.go`） | `PersistedRecord`、`PersistedOperation`、`PersistedPairingCandidate`、`NotifyRecord` 均使用既有 `d.rem() > 0` 可选尾段追加 `PQPublicKeys`（去重管理端 ML-DSA 公钥）、候选 PQ 槽名与 `PQUpgrade` 操作字段 | 旧版 `v3` 二进制记录无尾段，直接原地读取 |

### 7.2 能力版运行与自动上报

- **新账户**：在升级后的客户端上新建账户直接以 **`State v4`** 创世（同时生成 `DEVICE_ED`、`DEVICE_X`、`DEVICE_MLKEM`、`DEVICE_MLDSA` 并使用 `v4` HKDF 恢复码）。
- **既有 `v3` 账户设备升级后**：
  1. daemon、普通客户端、管理端在启动并完成登录后，若本地尚未生成 `DEVICE_MLKEM`（管理端还检查 `DEVICE_MLDSA`），自动在本地壳安全存储生成并持久化。
  2. 用现有 `DEVICE_ED` 签 `"ra4/pq-bind\x00" || str(account) || str(device) || edPub[32] || xPub[32] || lp(mlkemPub) || lp(mldsaPub)`，幂等调用 `PutDevicePQKeys` 上报中继。
  3. 上报失败按普通网络重试（后台自动再试），不阻塞既有 `v3` 会话与终端使用。

### 7.3 管理端「设置 › 账户安全」升级卡与 `PendingOperation` 状态机

```mermaid
stateDiagram-v2
    [*] --> V3Checking: 管理端打开账户安全页 (head.Version == 3)
    V3Checking --> UnreadyList: 存在未通过自签绑定校验的存活成员
    UnreadyList --> V3Checking: 移除离线设备(复用 PendingOpActionRemove) / 设备升级后刷新
    V3Checking --> ReadyCard: 全部存活成员已就绪且无其他 PendingOperation
    ReadyCard --> BackupCodeSubpage: 点击「升级到抗量子加密」
    BackupCodeSubpage --> ClaimedOp: 生成 68 位新恢复码并勾选「已离线保存」
    ClaimedOp --> SignedAndSaved: claimOperationCAS(PendingOpActionPQUpgrade)<br/>封装 v4 GrantsFull + PrevSecret + 双签 v4 State & Lease<br/>写入 op.Signed
    SignedAndSaved --> Published: continueStateOpTask 上传 PutSecurityState(含 pq_public_keys)
    Published --> ActiveV4: 本地 CAS 安装 v4 head & Lease，清理 op
    ActiveV4 --> [*]
```

关键约束：

1. **管理端独立验签**：管理端调用 `ListDevices` 后，必须使用本机已验证 `head.Core.Members` 中的 `EdPublic` 逐一验签每台成员的 `pq_binding_signature`；不信任中继任何“已就绪”声明。
2. **互斥与崩溃恢复**：升级流程严格复用既有 `PersistedOperation`（`Kind = PendingOpKindState`，新增 `Action = PendingOpActionPQUpgrade = "pq_upgrade"`），与恢复码轮换、配对、移除设备、管理权交接通过 `bktOp` / `bktIntent` CAS 互斥；签发前先完整落盘 `op.Signed`，网络中断或页面崩溃重启后由 `resumePendingTask` 自动幂等续传。
3. **密钥轮换与历史连续性**：`v3 → v4` 转换状态必然递增 `ContentEpoch` 并携带 `PrevSecret(newSecret, oldSecret)`，所有成员及电脑无须重连、可继续无缝阅读升级前的历史会话与发送新消息。

### 7.4 管理权交接（Handoff）适配

- 普通客户端默认不持有 `DEVICE_MLDSA`。当用户在普通客户端进入「接管管理端」准备交接码（`PendingOpKindOffer`）时，壳同步生成 `DEVICE_MLDSA`，通过 `PutDevicePQKeys` 自签上报 `(mlkem_pub, mldsa_pub, pq_binding_sig)`，并在加密 `DeviceMeta` 中同时发布 `handoff_recovery_ed` 与 `handoff_recovery_pq_hash`。
- 原管理端在 `handoffAuthorityTask` 中同时核验候选端的 `handoff_recovery_pq_hash` 与 `ListDevices` 中经 Ed25519 自签验过的 `mldsa_pub`，随后签发 `v4 NewHandoff` 状态并将新管理端 `mldsa_pub` 附在 `PutSecurityStateRequest.pq_public_keys` 上链。

### 7.5 安装 `v4` 状态时的 `MLKemPubHash` 自检（fail-closed）

- 无论 daemon（`Endpoint.InitEndpoint` / `OpenEndpoint` / `InstallWithLease`）还是三端客户端（`Engine.ApplyRecord` / `installRecordTask` / 配对 `handleApproved`），在安装任何包含本设备 `selfID` 的 `v4` 状态前，**必须**验证：
  `PQPubHash(AlgMLKEM768, localDeviceMLKEMPub) == selfMember.MLKemPubHash`
- 若本机缺失 `DEVICE_MLKEM` 或哈希不相等，立即 fail-closed 返回 `devicesec.ErrUntrusted`，拒绝安装该状态，绝不静默跳过或降级。
- 若本设备在 `v4` 状态下已被移出 `Core.Members`，则正常按已移除设备转入 `Removed` 态。

### 7.6 启动增量验链（`clientcore/security/store_codec.go`）

将当前 `parseAndVerifyChain` 拆分为两条路径，避免客户端启动时对长链重复执行 $O(K)$ 次 ML-DSA-65 验签：

1. **网络 / 配对 / 恢复输入（`parseAndVerifyChainFull`）**：用于 `PairingPayload`、`GetRecoveryContext` 以及外部非持久化输入，从创世状态到 `head` 逐跳执行全量密码学验签（`VerifyGenesis` + 每跳 `VerifyTransition`，含全部双签与恢复声明双签）。
2. **本地已验证持久化记录加载（`parsePersistedChainVerifyHead`）**：用于 `DecodePersistedRecord`、`bootstrapTask`、`opCASTask`、`installRecordTask` 读取既有本地基线及 `NotifyRecord` 解码：
   - 解析 `states[0..K-1]` 并构建 `byHash` 索引（保障历史业务信封按 `Header.State` 查状态）；
   - 对 `0..K-1` 做纯 SHA-256 哈希链与不变量校验：`states[0].Core.Epoch == 1`、`states[0].Hash() == pin.Genesis`、`Pin.Verify(states[i])`、`Epoch` 连续递增、`states[i].Core.Parent == states[i-1].Hash()`、`Version` 单调不减；
   - 对 `head` 执行**完整密码学验签**（$K=1$ 验 `VerifyGenesis`，$K>1$ 验 `VerifyTransition(states[K-2], states[K-1], proof[K-1])`）；
   - 网络同步追加新增量 `states[K..K+m-1]` 时，`installRecordTask` 对每一跳新增状态执行完整 `VerifyTransition` 验签通过后再落盘。
3. **延伸校验统一按 `State.Hash()`**：将 `workflow_pairing.go`（`existingRepair`）与 `workflow_recovery.go`（`existingRec`）中既有的原始字节 `bytes.Equal(rawStates[i], prevRaw)` 改为 `State.Hash()` 比较（与 `Endpoint.CheckExtension` 一致），兼容不同 `GrantsMode` 裁剪形态。

---

## 8. 防降级规则矩阵

| 攻击面 / 边界 | 强制规则 | 触发失败行为 |
|---|---|---|
| 状态版本回退（`v4 → v3`） | `VerifyTransition` 与中继 `PutSecurityState` / `SubmitRecovery` 仅允许 `(3→3)`、`(3→4)`、`(4→4)` | 立即拒绝（`ErrInvalid` / `InvalidArgument`） |
| 中继扣留 `v3 → v4` 状态重放旧 `v3` | 本地状态链版本与 `Epoch` 只增不减；未收到 `v4` 的离线设备旧 `v3` 租约最多存活 `MaxLeaseTTL = 72h` 且受持久化时间下界 `floor_ms` 约束 | 旧租约过期后自动停止控制指令执行 |
| `v4` 状态下提交 `v3` 租约 | `Lease.Verify(head)` 要求 `lease.Version == head.Core.Version` | 拒绝安装租约（`ErrInvalid`） |
| `v4` 账户配对降级为 `v3` | `v4` 账户仅发起 `PairTrustDescriptorV4` + `1216 B` 混合 KEM；加入端解析到 `v4 trust` 后强制校验 `commit_I`、`kem_enc`、双签 `PairApproval` 与 `v4 head` | 中止配对（`ErrUntrusted`） |
| `v4` 账户管理端 / 恢复 RPC 剥离 PQ 签名 | 中继在 `head.Core.Version == 4` 时，对管理端 `Login`、`DeleteAccount`、`ApprovePairing`、`GetRecoveryContext`、`SubmitRecovery`、`CompleteRecovery` 强制校验 `Ed25519 && ML-DSA-65` | 拒绝请求（`PermissionDenied` / `InvalidArgument`） |
| 恢复码查询伪装 `v3` 派生 | 按 `v3` 派生回退查询 `GetRecoveryContext` 返回链后强制校验 `head.Core.Version == 3` | 若 `head >= v4` 直接拒绝（`ErrUntrusted`） |
| 中继在迁移时篡改成员 `ML-KEM` 公钥 | 管理端按 `head.Core.Members` 的 `EdPublic` 验 `pq_binding_signature`；成员安装 `v4` 状态时自检 `PQPubHash(localMLKEM) == self.MLKemPubHash` | 任一不符立即拒绝（`ErrUntrusted` fail-closed） |
| 跨算法或跨对象签名重放 | `PQPubHash` 含 `alg` 与长度；每个双签对象使用独立非空 `ra4/...` 消息前缀与独立 ML-DSA `ctx` | 验签恒失败（`ErrUntrusted`） |

---

## 9. 私钥托管（Daemon 与三端壳）

新增私钥均按标准种子格式保存：`ML-KEM-768` 存 `64 B` 种子（`d || z`，由 `crypto/mlkem.NewDecapsulationKey768` 展开），`ML-DSA-65` 存 `32 B` 种子（`ξ`，由 `mldsa65.NewKeyFromSeed` 展开）。临时配对密钥仅驻留内存，不落盘，用完立即销毁。

| 端 | 持久化载体 | 新增槽位 | 运算执行位置与内存清理 |
|---|---|---|---|
| **Go Daemon** | `0600` 权限 `security-v4.db` 新增单行表 `device_pq_keys` | `mlkem_seed[64]`、`mlkem_pub[1184]`（daemon 永不生成 ML-DSA） | Go 进程内调用标准库 `crypto/hpke` + `crypto/mlkem`；`Endpoint.Close()` 中 `clear()` 清零 |
| **Android 壳** | 现有 Android Keystore 硬件主密钥 AES-256-GCM 加密的 `security-v4-keys.bin`（`SecurityStoreV4.kt`） | `device:mlkem`、`device:mldsa`、`cand-mlkem:<slot>`、`cand-mldsa:<slot>`；内存态 `ephem-hybrid:<slot>` | 调用 `corebind` 原生 Go 函数执行混合 HPKE / ML-DSA 运算；Kotlin `finally` 中 `fill(0)` 清零临时 `ByteArray` |
| **iOS 壳**（最低目标保持 **iOS 17**，不依赖 iOS 26 CryptoKit） | 现有 Keychain 独立 service + `kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly` + `kSecAttrSynchronizable = false`（`SecurityStoreV4.swift`） | `deviceMlkem`、`deviceMldsa`、`candMlkem:<slot>`、`candMldsa:<slot>`；内存态 `ephemHybrid:<slot>` | 通过 `RACore` 调用 `Corebind` 原生 Go 函数；Swift 侧用完清零临时字节缓冲区 |
| **网页壳** | IndexedDB `keys` 表沿用既有 `SealedLocalValue` 模式：以不可导出 WebCrypto `AES-256-GCM` `WRAP_KEY` 封装后存密文（`security-store-v4.ts`） | `DEVICE_MLKEM`、`DEVICE_MLDSA`、`cand:mlkem:<slot>`、`cand:mldsa:<slot>`；内存态 `ephem:hybrid:<slot>` | 混合 HPKE 解封装时先由不可导出 WebCrypto `X25519` `CryptoKey` 对 `enc[1088:1120]` `deriveBits` 得 `32 B` `ssT`，再短暂解封 `64 B` `mlkemSeed` 送同线程 `core.wasm` 经 `hpke.NewHybridPrivateKey` 解封装；JS `finally` 与 Go `defer clear` 双重清零。同时更新 `security-notify-idb.ts` 的 `readV4RecordForNotify()` 读取 `DEVICE_MLKEM` 与 `WRAP_KEY`，保证 Service Worker（`sw-notify.ts`）在无预解密 `NotifyBlob` 时仍可解开 `v4 head Grant` 展示通知 |

- **网页托管安全差异说明（第二阶段写入 `docs/architecture.md` 第 9 节）**：网页端的经典 `Ed25519` / `X25519` 私钥由浏览器 WebCrypto 以不可导出 `CryptoKey` 持有，而浏览器目前尚无原生 `ML-KEM-768` / `ML-DSA-65` WebCrypto 接口，因此 PQ 种子以不可导出 WebCrypto `AES-256-GCM` 主密钥加密存放在 IndexedDB，仅在签名或解封装瞬间解封进入 `core.wasm` 线性内存并立即清零。该模式同样阻止从磁盘/IndexedDB 直接导出明文私钥；但若页面运行期遭遇同源 XSS，攻击者在运算窗口内可读取 PQ 种子（这与同源 XSS 本即可调用页面内 `CryptoKey` 驱动管理端签发操作处于同一浏览器同源信任边界）。

### 9.1 `clientcore` 壳效应接口扩展（`proto/remoteagent/core/v1/security.proto`）

- `SecurityKeyKind` 新增：`DEVICE_MLKEM = 6`、`DEVICE_MLDSA = 7`、`CANDIDATE_MLKEM = 8`、`CANDIDATE_MLDSA = 9`、`EPHEMERAL_HYBRID_KEM = 10`。
- `SecurityKeySignEffect` 新增 `string context = 5;`（ML-DSA `ctx` 字符串）。
- `SecurityKeyEncapsulateEffect` 复用既有 `recipients` 字节数组：长度 `32 B` 走 `v3 DHKEM(X25519)`，长度 `1216 B` 走 `v4 MLKEM768X25519()`（支持 `Grant` 封装与配对 `Export`）。
- 新增 `SecurityKeyDecapsulateEffect` / `SecurityKeyDecapsulatedEvent`：由壳组合本机不可导出 `X25519` 协商与短暂解封的 `ML-KEM-768` 种子完成 `hpke.NewHybridPrivateKey` 解封装，返回 `32 B` 时期密钥或配对 `kem_ss`，不把长期 PQ 私钥暴露进 sans-IO `Engine` 内存。
- `SecurityStorageEffect`（`BATCH_COMMIT`）与 `SecurityStorageResultEvent`（`READ_BOOTSTRAP`）对称扩展 `promote_candidate_mlkem_slot`、`promote_candidate_mldsa_slot` 与 `has_device_mlkem` / `device_mlkem_pub` / `has_device_mldsa` / `device_mldsa_pub`。

---

## 10. 体积、上限常量调整与性能预算

### 10.1 关键对象精确体积对比

| 对象 | `v3` | `v4`（10 台设备） | `v4`（32 台设备） | `v4`（128 台满载） |
|---|---:|---:|---:|---:|
| `Core`（每条状态） | 10 设备 `1.08 KB` / 128 设备 `11.64 KB` | `1.47 KB`（`+384 B`） | `4.13 KB` | `15.74 KB` |
| `State`（`GrantsFull`，仅上传一次） | 10 设备 `2.28 KB` / 128 设备 `25.8 KB` | `16.9 KB` | `46.0 KB` | `172.3 KB` |
| `State`（`GrantsSingle`，日常同步与配对 `head`） | 同上 | **`6.2 KB`** | **`9.0 KB`** | **`20.6 KB`** |
| `State`（`GrantsOmitted`，配对/恢复历史链） | 同上 | **`4.9 KB`** | **`7.6 KB`** | **`19.2 KB`** |
| `LeaseCertificate` | `~180 B` | `~3.49 KB` | `~3.49 KB` | `~3.49 KB` |
| `RecoveryStatement` | `~270 B` | `~5.52 KB` | `~5.52 KB` | `~5.52 KB` |
| 整条配对链（50 状态，典型 10 设备） | `~114 KB` | **`~248 KB`**（含去重 `1.95 KB` 管理端 ML-DSA 公钥） | `~383 KB` | `~964 KB` |
| 满载配对链（256 状态，128 设备） | `~6.6 MiB`（`v3` 需裁剪） | `~1.26 MiB` | `~1.95 MiB` | 未压缩 `~4.92 MiB`；启用 `COMPRESSION_DEFLATE` 后约 `~1.1 MiB` |

### 10.2 必须同步调整的上限常量清单

| 文件 | 常量 / 位置 | 现值 | 新值 | 调整依据 |
|---|---|---:|---:|---|
| `shared/devicesec/codec.go` | `MaxStateBytes` | `64 KiB` | **`256 KiB`** | 容纳 128 成员 `GrantsFull`（`172.3 KiB`）上传 |
| `shared/devicesec/codec.go` & `lease.go` | `MaxLeaseBytes`（替换硬编码 `512`） | `512 B` | **`4 KiB`** | 容纳 `v4 LeaseCertificate`（`~3,489 B`） |
| `shared/devicesec/codec.go` & `recovery.go` | `MaxRecoveryStatementBytes`（替换对 `MaxHeaderBytes` 复用） | `4 KiB` | **`8 KiB`** | 容纳 `v4 RecoveryStatement`（`~5,520 B`） |
| `shared/devicesec/codec.go` | `MaxPairChainBytes` | `2 MiB` | **`8 MiB`** | 容纳 256 状态满载未压缩链（同时在 `startBuildPairDelivery` 与 `internal/e2e/pair.go` 对 `PairingPayload` 开启既有 `COMPRESSION_DEFLATE`） |
| `clientcore/security/store_codec.go` | `maxStoreBlobBytes` | `4 MiB` | **`8 MiB`** | 与满载 256 状态本地持久化记录对齐 |
| `clientcore/security/store_codec.go` | `Lease` / `RecoveryProofs` 解码字段上限 | `4 KiB` / `4 KiB` | **`8 KiB` / `8 KiB`** | 容纳 `v4 Lease` 与 `v4 RecoveryStatement` |
| `internal/server/server.go` | `maxAuthRequestBytes` | `16 KiB` | **`32 KiB`** | 容纳 `v4` 创世与双签配对 `RegisterDevice`（约 `8.5–12 KiB`），仍 $\le$ `smallRPCBodyBytes`（`64 KiB`）保留在 `smallRPCPool` |
| `internal/server/server.go` | `maxPairingRequestBytes` | `2 MiB` | **`8 MiB`** | 与 `MaxPairChainBytes` 及 `maxRequestBytes` 对齐 |
| `internal/server/security_state.go` | `maxSecurityBatchBytes` | `1 MiB` | **`2 MiB`** | 容纳单批多条高成员数 `v4` 状态上传 |
| `internal/server/pairing.go` | 配对字段定长/上限校验 | `v3` `32 B` | 新增 `v4` 精确长度校验 | `initiator_kem_public=1216 B`、`kem_enc=1120 B`、`joiner_nonce/initiator_nonce=32 B`、`device_mlkem_public_key=1184 B`、`device_pq_signature=64 B`、`approval_pq_signature=3309 B` |
| `scripts/core/build.sh` | `WASM_BROTLI_BUDGET` / `ANDROID_ARM64_SO_BUDGET` / `IOS_ARM64_BUDGET` | `4.57M` / `15.72M` / `21.65M` | 阶段二实测确认 | 引入标准库 `crypto/mlkem`、`crypto/hpke` 与单一子包 `mldsa65` 预计增幅约 `35–75 KB`（brotli WASM）与 `120–260 KB`（arm64 原生）；若超出当前冻结余量，按 [architecture.md](architecture.md) 第 17 节单独提交一次带前后精确字节对比的预算调整 |

### 10.3 性能预算

| 路径 | 预期开销 | 说明 |
|---|---|---|
| 业务热路径（命令、事件、终端流、图片、直连收发） | **`+0 B` / `+0 µs`** | 完全零改动 |
| 客户端启动加载本地持久化链（256 状态） | WASM **`< 2 ms`** / 原生 **`< 0.3 ms`** | 由 256 次 ML-DSA 验签（`~180 ms`）降为 256 次 SHA-256 + 1 次 `head` 双签 |
| 单跳状态同步安装（1 次 ML-DSA-65 验签 + 1 次混合 HPKE 解封装） | 原生 `< 0.3 ms` / WASM `< 1.8 ms` | 冷路径，仅成员变化时触发 |
| 管理端续签租约（每 12–72 小时 1 次 ML-DSA-65 签名） | 原生 `< 0.3 ms` / WASM `< 2.0 ms` | 冷路径 |
| 管理端成员变更或 `v3→v4` 升级（10 台设备） | 原生 `< 2 ms` / WASM `< 10 ms` | 10 次混合 HPKE 封装 + 2 次 ML-DSA-65 签名 |

---

## 11. 必测向量、负向测试与端到端验收方案

所有单测必须确定性运行（不依赖墙钟睡眠，Go 并发测试优先 `testing/synctest`），每条新增测试须确认去掉实现后会失败：

1. **`v4` 原语与编解码金样向量**：
   - `MLKEM768X25519` HPKE `Grant` 封装与解封装（验证 `precomputedX25519Exchanger` 与原生 `ecdh.PrivateKey` 输出逐字节一致）。
   - `GrantsHash` RFC 6962 Merkle 根与 `GrantsFull` / `GrantsSingle`（覆盖 $N = 1, 2, 3, 7, 8, 128$ 边界索引）/ `GrantsOmitted` 三态 `State.Hash()` 恒等向量；负向：篡改 `GrantsSingle` 密文、设备名或兄弟哈希被 `ParseState` 拒绝。
   - 68 位恢复码解码 → `v4` HKDF 双种子派生确定性向量。
2. **双签防剥离与跨域负向测试**：
   - 覆盖 `v4` 的 `State`、`LeaseCertificate`、`RecoveryStatement`、`PairApproval`、`MachineReplacementProof`、管理端 `Login`、`DeleteAccount`、`GetRecoveryContext`、`CompleteRecovery`：
     - Ed25519 合法但 `pq_signature` 缺失 / 全 0 / 损坏 → 拒绝；
     - ML-DSA-65 合法但 Ed25519 损坏 → 拒绝；
     - 跨 `ctx` 重放（例如把 `State` 签名塞进 `Lease`）→ 拒绝。
3. **配对混合 KEM 与 8 位手输码负向测试**：
   - 正向：二维码链接（带 `c=`）与 8 位手输码（无 `c=`）均生成一致 4 emoji SAS 与 `pair_key`。
   - 负向 1：中继替换 `pk_I -> pk_M` 但保留原 `commit_I` → `RevealPairing` 与加入端校验均拒绝。
   - 负向 2：8 位手输码场景下中继构造活跃 MITM（同时替换 `commit_I -> commit_M` 与 `pk_I -> pk_M`）→ 两侧 `transcript` 不同且派生 `SAS_I != SAS_J`。
   - 负向 3：乱序 `Reveal`（未 `JOINED` 先揭示）、重复 `JoinPairing` 覆盖 $r_J$、`Reveal` 篡改 `trust` 版本为 `v3`、伪造 `device_pq_signature` → 全部拒绝。
4. **原地迁移、防降级与自检测试**：
   - `v3 → v3 → v4 → v4` 连续过渡、跨边界 `PrevSecret` 回溯解密升级前历史 `v3` 业务信封。
   - `v4 → v3` 状态降级、`v4 head` 搭 `v3` 租约、`v4` 账户尝试单签管理端 `Login` / `DeleteAccount` / `GetRecoveryContext`、以 `v3` 恢复码派生回退查询 `v4` 账户 → 全部拒绝。
   - `v4` 状态中本设备 `MLKemPubHash` 与本地 `DEVICE_MLKEM` 不符 → daemon 与 `clientcore` 均 fail-closed 返回 `ErrUntrusted`。
   - 启动增量验链 vs 网络全量验链测试：本地篡改历史某跳 `Parent` 哈希仍被启动检查拦下；网络送来篡改的历史某跳签名被全量检查拦下。
5. **`peerwire` KDF 叠加测试**：
   - `v4 head` 下正确 `(ss_x25519, psk_epoch)` 互通；`psk_epoch` 不符（模拟无内容时期密钥的量子中继）或 `ss_x25519` 不符（模拟同账户另一成员）均解密失败。
6. **阶段二隔离环境真实 CLI 端到端验收方案**：
   - 全程执行 `unset RA_SESSION RA_EXE REMOTE_AGENT_HOME`，使用独立 `RA_DEV_DIR` 与 `ios/scripts/dev-env.sh start --no-account`（示例地址 `http://127.0.0.1:<port>`）。
   - 因为升级后客户端新建账户直接以 `v4` 创世（不在产品代码加测试降级开关），验收时先用 `origin/main` 二进制在同一 `RA_DEV_DIR` 建好真实 `v3` 账户并配对一台真实 `v3` daemon，然后**不删库原地切换**到本分支构建的 server、daemon 与网页客户端，完整验证：自动上报 `PQKeyBinding` → 管理端账户安全页升级卡完成 `v3 → v4` 升级 → 电脑与客户端继续收发消息且真实 CLI 终端可用 → 以 `v4` 混合 KEM 流程再配对一台新设备。

---

## 12. 完整依赖点清单

### 12.1 Protobuf 定义与三端生成产物

| 文件 | 阶段二改动要点 |
|---|---|
| `proto/remoteagent/v1/relay.proto` | 按第 3.7 节追加 additive 字段与 `PutDevicePQKeys` RPC（`Relay-Impact: additive`） |
| `proto/remoteagent/v1/remote.proto` | `PairingPayload` 新增 `approval_pq_signature`、`pq_public_keys`；`DeviceMeta` 新增 `handoff_recovery_pq_hash` |
| `proto/remoteagent/v1/local.proto` | `MachineReplacementProof` 新增 `pq_signature` |
| `proto/remoteagent/core/v1/security.proto` | 新增 PQ `SecurityKeyKind`、`SecurityKeySignEffect.context`、`SecurityKeyDecapsulateEffect/Event`、存储扩展字段 |
| `proto/remoteagent/core/v1/security_view.proto` | `AccountSecurityViewModel` 新增抗量子升级卡视图（未就绪设备列表、升级子页与已启用状态行） |
| `proto/remoteagent/core/v1/relay_pipe.proto` | `RelayRpcMethod` 新增 `RELAY_RPC_METHOD_PUT_DEVICE_PQ_KEYS` |
| `gen/**`、`ios/RemoteAgentCore/Sources/RAProto/**`、`web/src/gen/**` | 根目录、`ios`、`web`（`pnpm run gen`）三处同步重新生成 |

### 12.2 共享协议与密码学包（`shared/`）

| 文件 | 职责与改动要点 |
|---|---|
| `shared/devicesec/codec.go` | 新增 `StateVersionV4 = 4`、`AlgMLDSA65` / `AlgMLKEM768`、`PQPubHash`、`PQVerifyFunc`、`PQKeyLookup`；更新 `MaxStateBytes`、`MaxLeaseBytes`、`MaxRecoveryStatementBytes`、`MaxPairChainBytes` |
| `shared/devicesec/grants_merkle.go`（新建） | RFC 6962 `GrantsHash` Merkle 根计算、单叶包含证明生成与校验 |
| `shared/devicesec/state.go` | `v4 Core` / `v4 State`（含三态 `GrantsMode`、`PruneGrantsFor`）编解码、双签校验、`v3→v4` 与 `v4→v4` 转换规则、`v4→v3` 拒绝 |
| `shared/devicesec/hpke.go` | 新增 `v4 Grant` `info`/`aad` 域隔离构造与混合 HPKE 接口封装/解封装分派 |
| `shared/devicesec/lease.go` | `v4 LeaseCertificate` 编解码、双签校验与版本绑定 |
| `shared/devicesec/recovery.go` | `v4 RecoveryStatement` 编解码、双签校验、恢复码 `v4` HKDF 双种子派生辅助函数 |
| `shared/devicesec/approval.go` | `v4 PairApproval` 与 `MachineReplacementProof` 双签校验 |
| `shared/devicesec/pairing.go` & `pair.go` | `PairTrustDescriptorV4`、`PairCommitV4`、`PairTranscriptV4`、`DerivePairSecretsV4`（SAS 仅由 `r_I \|\| r_J` 与转录本派生，`pair_key` 叠加 `kem_ss`） |
| `shared/devicesec/handoff.go` & `identity.go` | `v4` 管理权交接状态构造与 `PQKeyBinding` 签名消息构造 |
| `shared/devicesec/envelope.go` | **零改动**（业务信封头版本号保持 `3`，`Header.State` 绑定 `v4 State.Hash()`） |
| `shared/peerwire/codec.go` & `shared/linkcore/session.go` | 新增 `DeriveEpochPSK` 与 `DeriveKeyWithPSK`（`v4` `ss_x25519 \|\| psk_epoch`），保留 `v3` `DeriveKey` |
| `shared/deps_test.go` | **保持零修改** |

### 12.3 Go Daemon、CLI 与传输层（`internal/`、`cmd/`、`go.mod`）

| 文件 | 职责与改动要点 |
|---|---|
| `go.mod`、`go.sum` | 引入 `github.com/cloudflare/circl`（仅使用 `sign/mldsa/mldsa65` 子包） |
| `internal/pqcrypto/`（新建） | 封装标准库 `crypto/hpke.MLKEM768X25519()`、`crypto/mlkem`、`circl/.../mldsa65` 并向 `devicesec` 注入 `PQVerifyFunc` 与混合 HPKE 收发器 |
| `internal/deviceauth/{keys.go,endpoint.go,lease.go,peer.go,state.go}` | `security-v4.db` 新增 `pq_public_keys` / `device_pq_keys` 表、ML-KEM 密钥自动生成、`v4` 链安装与 `MLKemPubHash` fail-closed 自检、`v4` 混合 `OpenGrant`、`peerwire` `psk_epoch` 派生 |
| `internal/e2e/{e2e.go,pair.go,approval.go,replacement.go,account_delete.go}` | `v4` 混合 KEM 配对、压缩 `PairingPayload`、双签 `PairApproval` / `MachineReplacementProof` / `DeleteAccount` |
| `internal/relay/{account.go,pair.go,pair_admission.go,security.go,direct.go}` | Daemon 自动上报 `PutDevicePQKeys`、CLI `account join` 支持 `v4` 配对、`GetSecurityStates` 拉取 `pq_public_keys`、直连模块接入 `v4 peerwire psk_epoch` |
| `internal/transport/direct/identity.go` | 直连 `PeerIdentity` 传递 `head` 对应 `psk_epoch`（`v4` 非空、`v3` 为空） |
| `cmd/remote-agent/account.go` | 核对 `account join` / `status` 输出与 `v4` 账户展示 |

### 12.4 中继服务端（`internal/server/` 与中继可见面金样）

| 文件 | 职责与改动要点 |
|---|---|
| `internal/server/store.go` | 新增 `pq_public_keys` 与 `device_pq_keys` SQLite 表及读写方法 |
| `internal/server/server.go` | 调整 `maxAuthRequestBytes`（`32 KiB`）与 `maxPairingRequestBytes`（`8 MiB`） |
| `internal/server/services.go` | 校验 `v4` 管理端 `Login` 双签；注册 `PutDevicePQKeys` RPC；`checkEnvelope` 零改动 |
| `internal/server/security_state.go` | 接收 `v3`/`v4` `GrantsFull` 状态、强拒 `v4→v3` 降级、落盘 `pq_public_keys`、按调用方 `PruneGrantsFor` 返回、上调 `maxSecurityBatchBytes`（`2 MiB`） |
| `internal/server/security_lease.go` | 校验 `v4` 双签租约与版本匹配 |
| `internal/server/pairing.go` | 支持 `v4` 混合 KEM 配对三步校验（`commit_I`、`JOINED` 冻结 `enc`/`r_J`、`Reveal` 核验 `r_I`、双签 `ApprovePairing`） |
| `internal/server/recovery.go` | 支持 `v4` 双签 `GetRecoveryContext`、`SubmitRecovery`、`CompleteRecovery`，返回 `GrantsOmitted` 链与 `pq_public_keys` |
| `internal/server/account_delete.go` | `v4` 账户强制双签校验 `DeleteAccount` |
| `internal/server/enrollment.go` & `directory.go` | `RegisterDevice` 校验双签批准与设备 PQ 绑定；`ListDevices` 返回 `mlkem_public_key`、`mldsa_public_key`、`pq_binding_signature` |
| `internal/relayproto/testdata/relay_surface.golden` | `go test ./internal/relayproto -update -additive "..."` 更新金样 |

### 12.5 共享客户端核心（`clientcore/`）

| 文件 | 职责与改动要点 |
|---|---|
| `clientcore/go.mod`、`clientcore/go.sum` | 同步引入 `github.com/cloudflare/circl`（仅用 `sign/mldsa/mldsa65`） |
| `clientcore/pqverify/`（新建） | 纯确定性 ML-DSA 验签与恢复码种子公钥派生/确定性签名受控网关 |
| `clientcore/corebind/{core.go,crypto.go}` & `clientcore/cmd/corewasm/main.go` | 壳执行器层实现 `MLKEM768X25519` 封装/解封装（含 `precomputedX25519Exchanger`）、ML-KEM-768 与 ML-DSA-65 密钥生成与签名 |
| `clientcore/security/store_codec.go` | 拆分 `parseAndVerifyChainFull` 与 `parsePersistedChainVerifyHead`；可选尾段扩展 `PQPublicKeys` 与升级操作；更新解码上限 |
| `clientcore/security/engine.go` & `effects.go` & `task.go` | 接入 `PQKeyLookup`、`SecurityKeyDecapsulateEffect`、`MLKemPubHash` fail-closed 自检、`CoordInfo` 透传 `v4` `psk_epoch` |
| `clientcore/security/recovery_code.go` & `replacement.go` | 支持 `v4` HKDF 双派生恢复码与双签 `PairApproval` / `MachineReplacementProof` |
| `clientcore/security/workflow*.go`（`workflow.go`、`workflow_sync.go`、`workflow_op.go`、`workflow_authority.go`、`workflow_pairing.go`、`workflow_recovery.go`、`workflow_notify.go`、`relay_rpc.go`、`reasons.go`） | 新账户 `v4` 创世、自动上报 `PutDevicePQKeys`、`PendingOpActionPQUpgrade` 升级状态机、`v4` 混合 KEM 配对、管理权交接 PQ 适配、`v4` 紧急恢复与 `v3` 回退防降级、管理端双签 `Login`/`DeleteAccount`、`existingRepair`/`existingRec` 改为按 `State.Hash()` 比较、`Notify` 解开 `v4` `head Grant` |
| `clientcore/sync/security_wire.go` | 同步 `ListDevices` 中的 PQ 公钥绑定字段供升级卡与交接使用 |
| `clientcore/transport/coordinator.go` | `v4 head` 下为 `peerwire` 注入 `psk_epoch` |
| `clientcore/screens/security.go` | 在 `BuildAccountSecurity` 中投影抗量子升级卡（未就绪设备、移除入口、升级按钮、恢复码确认子页、已启用状态行） |
| `clientcore/app/deps_test.go` & `scripts/core/build.sh` | 受控网关与 AST 禁令登记；核对核心产物体积预算 |

### 12.6 三端壳与多语言文案

| 文件 | 职责与改动要点 |
|---|---|
| `i18n/messages/security.json` 及生成产物 | 新增升级卡、未就绪设备提示、恢复码升级说明与状态文案，运行 `python3 scripts/i18n.py generate` 与 `lint` |
| `web/src/core/{security-store-v4.ts,security-notify-idb.ts,runtime.ts,host.ts}`、`web/src/sw-notify.ts`、`web/src/views/Security.tsx` | IndexedDB `SealedLocalValue` 托管 `DEVICE_MLKEM`/`DEVICE_MLDSA` 与候选槽、执行 `SecurityKeyDecapsulateEffect`、SW 推送解密适配、渲染升级卡 |
| `android/core/.../SecurityStoreV4.kt`、`android/app/.../{Vault.kt,ui/Recovery.kt}` | Keystore 加密密钥文件托管新 PQ 槽、桥接 `corebind`、渲染升级卡 |
| `ios/RemoteAgentCore/Sources/RACore/SecurityStoreV4.swift`、`ios/RemoteAgent/Data/Vault.swift`、`ios/RemoteAgent/UI/Settings/AccountSecurityScreen.swift` | Keychain 托管新 PQ 槽（保持 iOS 17 最低版本）、桥接 `Corebind`、渲染升级卡 |

### 12.7 金样、测试向量与阶段二正式文档更新

| 文件 | 阶段二处理方式 |
|---|---|
| `internal/deviceauth/testdata/*`、`internal/e2e/testdata/*`、`testdata/authority-oracle/*`、`web/src/testdata/authority/vectors.json`、`ios/testdata/authority-v3.json` | 保留既有 `v3` 金样回归不破坏；在 `shared/devicesec`、`internal/deviceauth`、`internal/e2e`、`clientcore/security` 与 `shared/peerwire` 新增第 11 节所列全部 `v4` 向量与负向测试 |
| `testdata/screens/*.golden.pb` | 若 `settings_overview` 或相关视图模型金样受影响则同步核对更新 |
| `docs/scope.md` | 写入「被攻破普通成员设备 + 量子计算机」不在当前防护范围的明确边界，注明待 Go 标准库公开 `crypto/mldsa` 后再评估 |
| `docs/architecture.md` | 更新第 9 节安全与恢复为 `v3/v4` 能力版完整规格，写明网页端 IndexedDB 不可导出 AES-GCM 封装 PQ 种子与原生端的托管差异 |
| `docs/transport.md` | 按第 6.3 节改写第 318 行 `peerwire` KDF 约定 |
| `docs/plan.md` | 保留既有全部后续路线，仅追加「抗量子清理版（删除 `v3` 写入路径并提升协议版本号）」后续项 |
| `docs/README.md` | 阶段二正式文档合并完成后移除 `post-quantum-draft.md` 草案条目并删除草案文件 |
