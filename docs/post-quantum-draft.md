# 抗量子安全状态（PQ State）与原地迁移设计草案

本文规定 `remote-agent` 抗量子（后量子）密码学改造的协议格式、域隔离标签、配对序列、`peerwire` 密钥叠加、原地迁移状态机、防降级规则、私钥托管边界、体积与性能实测数据、测试向量和依赖清单。本文**只描述设计**，不包含已上线验收记录（验收后记入 [acceptance-notes.md](acceptance-notes.md)）；涉及的产品范围边界同步写入 [scope.md](scope.md)，长期架构结论在落地后汇总至 [architecture.md](architecture.md) 与 [transport.md](transport.md)，清理版作为后续路线记入 [plan.md](plan.md)。

> 工程定位与阅读建议：本文仅涵盖基于 Go 标准库（`crypto/hpke`、`crypto/mlkem`）与成熟开源实现（`circl/mldsa65`）的端到端加密协议工程集成方案，不涉及密码分析或新密码原语研究。日常开发请勿整篇加载本文件，确需修改抗量子相关代码时按章节在短会话内按需读取；深度协议推演可优先使用 Sonnet 5.6 或 `agy`。

> 术语约定：为避免与已有「存储 v4」（`internal/deviceauth/endpoint.go:25` 的 `storageVersion = 4`、`clientcore/security/store_codec.go:21` 的 `storeCodecVersion = 4`、`security-v4.db`）重名，本文用 **PQ 状态（`StateVersionPQ = 4`）** 指代新的抗量子安全状态，用 **经典状态（`StateVersionV3 = 3`）** 指代既有安全状态；二者共用不升版本号的 `EnvelopeVersion = 3` 业务信封头。

---

## 1. 威胁模型、范围边界与零变更热路径

### 1.1 防护目标

防护模型为 **「外部窃听者 / 不可信中继 + 未来密码学相关量子计算机（CRQC，先录后解与伪造经典签名）」**：

1. **防先录后解（HNDL）**：防止窃听者或中继记录今天的内容密钥分发（`Grant`）、配对密文（含 `JoinerMeta` 设备名与入组载荷）或 `peerwire` 传输密文，并在未来用量子计算机恢复 X25519 共享秘密后解密。
2. **防控制面伪造**：防止拥有量子计算机的攻击者或中继伪造管理端或恢复码的 Ed25519 签名，从而篡改成员链（`State`）、伪造状态租约（`LeaseCertificate`）、发起或完成非法恢复（`RecoveryStatement`）、审批未授权设备（`PairApproval`）、伪造归档替换证明（`MachineReplacementProof`），或在不可逆破坏操作（`DeleteAccount`、`DeleteMachineRecords`）上绕过校验。

### 1.2 明确排除的威胁与边界（同步写入 `docs/scope.md`）

以下四条安全边界在产品范围中明确声明，不在本改造中引入额外机制：

1. **不防「已被攻破的成员设备 + 量子计算机」**：已被攻破的成员设备本来就持有当前内容时期密钥（`ContentSecret`）；不给普通成员设备与 daemon 签发 ML-DSA 私钥，也不对单条业务信封或每次终端流做逐设备后量子重签。待 Go 标准库公开 `crypto/mldsa` 后再统一评估。
2. **升级前历史保持经典强度**：`StateVersionV3` 阶段已发出并归档的 `Grant` 密文与历史会话密文只具有经典（X25519）保密强度，升级到 PQ 状态只保护升级后轮换出的新 `ContentEpoch` 及其之后产生的新内容与新会话密钥。
3. **迁移窗口内的成员公钥自签信任**：在 `3 -> 4` 能力过渡窗口内，已有设备首次上报其 ML-KEM-768 公钥时，仅由该设备现有 Ed25519 长期身份私钥自签绑定（`pq-bind`）；进入 PQ 状态后该公钥哈希被管理端双签写入成员表。
4. **从创世验链的恢复端对 `v3` 前缀仅具经典认证强度**：对于从经典创世（`StateVersionV3`）升级而来的账户，新设备或恢复端沿历史链从创世验证至 `3 -> 4` 升级点时，升级点之前的经典前缀仅由 Ed25519 认证；升级点及之后的每一步均受 Ed25519 + ML-DSA-65 双签约束，且新账户直接以 `StateVersionPQ` 创世则全链具备后量子认证强度。

### 1.3 零变更热路径

以下路径**零改动**，避免对日常消息吞吐与交互延迟造成额外开销：

- 所有业务信封（`Command`、`Result`、`Meta`、`SessionKey`、`Event`、`Image`、`Notify`）继续使用 `EnvelopeVersion = 3` 与现有对称加密（AES-256-GCM / XChaCha20-Poly1305）及设备 Ed25519 签名（已有 256-bit 对称保密强度）。
- 终端字节流、推送载荷、普通成员设备登录（`AuthService.Login`）、DTLS、TLS 均保持现状。
- 普通成员客户端与 daemon **不生成** ML-DSA 私钥，只做 ML-DSA-65 验签与 ML-KEM-768 解封装。

---

## 2. 密码学原语、恢复码与依赖守卫

### 2.1 原语选型（不自写密码学、不自写 Combiner）

| 用途 | 选型与包路径 | 参数 / 尺寸 | 说明 |
|---|---|---|---|
| 混合 KEM / HPKE | Go 1.26 标准库 `crypto/hpke` (`hpke.MLKEM768X25519()`) + `crypto/mlkem` | `enc`: 1120 B；ML-KEM-768 公钥: 1184 B；seed: 64 B (`mlkem.SeedSize`) | 使用 `hpke.NewHybridPrivateKey` 组合壳托管的 X25519 `ecdh.KeyExchanger` 与 `mlkem.DecapsulationKey768`；统一采用 `hpke.ExportOnly()` (`0xFFFF`) 导出 32 B 一次性对称密钥，不自写 KEM combiner |
| 后量子签名 | `github.com/cloudflare/circl/sign/mldsa/mldsa65`（仅引入此子包） | 公钥: 1952 B；签名: 3309 B；seed: 32 B (`mldsa65.SeedSize`) | 遵循 FIPS 204（带显式上下文 `ctx`）；经由 `clientcore/pqverify` 网关接口注入 `shared/devicesec`，保持 `shared/deps_test.go` 零修改，待 Go 标准库公开 `crypto/mldsa` 后可原地替换 |
| 经典身份签名 | 既有 `crypto/ed25519` | 公钥: 32 B；签名: 64 B；seed: 32 B | 管理端与恢复码与 ML-DSA-65 组成双签（两签各自独立验证、必须同时通过） |
| 对称封装 / KDF / MAC | 既有 `crypto/aes`、`crypto/cipher`、`crypto/hmac`、`crypto/sha256`、`crypto/hkdf` | AES-256-GCM（32 B 密钥、12 B nonce、16 B tag）；HMAC-SHA256（32 B） | 仅在 Go 核心内完成内容密钥封装/解封装与 `ContentCommit` 核对 |

双签组合规则：所有双签对象在规范二进制载荷（或明确域隔离签名输入）上**同时**产出 `Ed25519` 签名（64 B）与 `ML-DSA-65` 签名（3309 B，FIPS 204 `ctx` 见第 4 节）；验证端先校验长度与字段边界，再依次验证 Ed25519 与 ML-DSA-65，任一失败即拒绝。

### 2.2 恢复码格式与防降级版本位

既有恢复码编码位于 `clientcore/security/recovery_code.go:24-92`：原始载荷为 **42 字节**（`genesisPrefix[10] || seed[32]`，无校验和），按 Crockford Base32 编码为 **68 字符**（`68 × 5 = 340` bit），末尾剩余 **4 bit 零填充位**；旧解码器 `DecodeRecoveryCode`（`recovery_code.go:88`）严格校验 `(value & ((1<<bits)-1)) != 0`，填充位非零立即拒绝。

PQ 恢复码复用同一 68 字符长度与分组格式，**将末尾 4 bit 填充位的最低 1 bit 作为版本标记位**（高 3 bit 仍必须为 0）：

| 末尾 4 bit | 语义 | 密钥派生 | 允许恢复的目标状态版本 | 回退规则 |
|---|---|---|---|---|
| `0b0000` | 经典恢复码（v3） | `recEd = ed25519.NewKeyFromSeed(seed[:])`，无 ML-DSA 私钥 | 仅 `head.Core.Version == StateVersionV3`（3） | 若中继返回 PQ 状态或 `NotFound`，直接报错，不尝试 PQ |
| `0b0001` | PQ 恢复码（v4） | `recEdSeed = HKDF-SHA256(ikm=seed[:], salt=nil, info="ra-pq/recovery-ed\x00", 32)`<br>`recPQSeed = HKDF-SHA256(ikm=seed[:], salt=nil, info="ra-pq/recovery-mldsa\x00", 32)` | 仅 `head.Core.Version == StateVersionPQ`（4） | **永不回退经典 v3**。若中继返回 `NotFound`、或返回 `head.Core.Version == 3` 的状态链，客户端立即硬拒绝（防量子中继伪造经典链降级攻击） |
| 其他值（`0b0010`..`0b1111`） | 保留 | — | 拒绝解码 | — |

旧客户端遇到 `0b0001` 恢复码会在 `DecodeRecoveryCode` 直接报错提示版本过旧，不会误派生成错误 Ed25519 密钥。

### 2.3 依赖守卫改动清单（`clientcore/app/deps_test.go`）

`shared/deps_test.go` **不做任何改动**：`shared/devicesec` 通过函数/接口注入接收 ML-DSA-65 验签器与 HPKE 导出封装器（与现有 `HPKESender` 注入风格一致），`shared/**` 不直接 import `circl`。

`clientcore/app/deps_test.go` 需要且仅需要以下 **5 处精确调整**（按当前源码行号）：

1. **`isNeverInCoreClosure`（`deps_test.go:25-35`）**：移除 `"crypto/hpke"`；对 `github.com/cloudflare/circl/...` 只放行 `sign/mldsa/mldsa65` 及其必需内部子包（`sign`、`sign/internal/dilithium/...`、`internal/sha3`、`simd/keccakf1600`），其余 `circl` 子包一律禁止进入闭包。
2. **`directForbidden`（`deps_test.go:53-57`）与 `forbidden`（`deps_test.go:250-254`）**：保留 `"crypto/hpke"`、`"crypto/ecdh"`，新增 `"crypto/mlkem"`；仅允许薄网关文件 `clientcore/corebind/crypto.go` 与 `clientcore/cmd/corewasm` 直接 import（对应 `deps_test.go:294` 放行条目）。
3. **新增 `circlGateways` 白名单（镜像 `ed25519Gateways`，`deps_test.go:72, 138, 173, 198, 294`）**：限定为单一网关包 `clientcore/pqverify`（只封装 `mldsa65.Verify`、`mldsa65.NewKeyFromSeed` 与只读公钥解析）。在闭包 BFS 中于 `circlGateways` 边界剪枝，隔离 `mldsa65` 传递依赖的 `crypto/rand`、`encoding/asn1 -> time / math/big`、`golang.org/x/sys/cpu -> os / syscall`；同时在 `disallowedCalls`（`deps_test.go:269`）中禁止在核心调用 `mldsa65.GenerateKey`（随机数与密钥生成一律留在壳/网关）。
4. **WASM 分支放宽 `crypto/ecdh` 与 `crypto/hpke` 禁令（`deps_test.go:149-151, 164, 207, 215`）**：现有 wasm 闭包检查（`allowNativeCorebind=false`）禁止 `crypto/ecdh` 与 `crypto/internal/fips140deps/time -> time`。因为网页端在 Go wasm 网关内运行 `hpke.MLKEM768X25519()` 并在 `corewasm` 组装 `hpke.NewHybridPrivateKey`（需要 `ecdh.KeyExchanger` 接口），设计上显式放宽 `cmd/corewasm` 与标准库 `crypto/hpke` 对 `crypto/ecdh` 及 `crypto/internal/fips140deps/time` 的依赖；其余 `clientcore/**` 业务包仍严禁直接 import `crypto/ecdh`、`crypto/hpke`、`crypto/mlkem`。
5. **`compress/flate.NewWriter` AST 禁令（`deps_test.go:272, 280`）**：仅对 `clientcore/security/deflate.go` 中的受限压缩辅助函数放行（用于 `PairingPayload` 的确定性 DEFLATE 压缩，见第 5.4 节；`shared/deps_test.go` 保持零修改），其余 `clientcore/**` 仍禁止调用 `flate.NewWriter` / `flate.NewWriterDict`。

---

## 3. 线上编码格式与 Proto 增量

### 3.1 拆分 `Version` 常量

`shared/devicesec/codec.go:22` 现有单一常量 `Version = 3` 同时被信封头、安全状态与 proto 投影引用。先拆分为三个语义独立的常量：

- `EnvelopeVersion uint8 = 3`：所有业务信封头版本号（保持不变）。
- `StateVersionV3 uint8 = 3`：经典安全状态版本。
- `StateVersionPQ uint8 = 4`：抗量子安全状态版本。

### 3.2 `PQ Core` 与 `ContentCommit`（无 Merkle / 无 `GrantsMode`）

`PQ State` 的 `Core` 采用与经典 `Core` 相同的长度前缀规范二进制编码（`encoder` / `decoder`），末尾固定追加 32 B `ContentCommit`：

```
CoreBody (PQ, Version = 4):
  u32       Version = 4              // 与经典 Core 相同，大端 u32
  lp        AccountID
  [32]byte  Domain
  u64       Epoch
  [32]byte  Parent                 // genesis 为 32×0x00
  u64       ContentEpoch
  u64       IssuedAt               // unix ms
  lp        AuthorityID
  [32]byte  AuthorityPQHash        // PQPubHash(AlgMLDSA65, authorityPQPub)
  [32]byte  RecoveryEd             // 32 B Ed25519 公钥
  [32]byte  RecoveryPQHash         // PQPubHash(AlgMLDSA65, recoveryPQPub)
  u32       len(Members)           // 严格按 Member.ID 字典序升序
    repeat Member:
      lp        ID
      u32       Kind               // Client=1, Machine=2
      [32]byte  EdPublic
      [32]byte  XPublic
      [32]byte  MLKemPubHash       // PQPubHash(AlgMLKEM768, mlkemPub)，必填非零
  u32       len(Removed)           // 严格按 DeviceID 字典序升序
    repeat:
      lp        ID                   // 只记 ID；被移除设备的 Kind、公钥与时间不进 Core

Core (PQ):
  CoreBodyBytes                    // 上述字节原样
  [32]byte  ContentCommit          // HMAC-SHA256(contentSecret, "ra-pq/content-commit\x00" || coreBodyHash[:])
```

哈希计算：
- `coreBodyHash = SHA-256("ra-pq/core-body\x00" || CoreBodyBytes)`
- `ContentCommit = HMAC-SHA256(contentSecret[32], "ra-pq/content-commit\x00" || coreBodyHash[:])`
- `Core.Hash() = SHA-256("ra-pq/core\x00" || CoreBodyBytes || ContentCommit[:])`

**验证规则**：成员设备用自己的混合私钥解开本设备的 `Grant` 得到 `secret[32]` 后，必须重新计算 `HMAC-SHA256(secret, "ra-pq/content-commit\x00" || coreBodyHash[:])` 并与 `Core.ContentCommit` 做常量时间比对；若不匹配则立即拒绝该状态（fail-closed）。由于 `ContentCommit` 在 `Core` 内并受管理端双签保护，不可信中继无法向某成员替换伪造的 `Grant`（即使使用该成员合法公钥重新封装随机秘密，也无法通过 `ContentCommit` 校验）。

### 3.3 `PQ State` 编码与 `State.Hash()`

为避免历史状态同步和配对链携带非本设备的 `Grant`（每条 PQ `Grant` 约 1.2 KB，128 成员全量约 155 KB），**`State.Hash()` 在 PQ 状态中不包含 `Grants`、签名与可选 PQ 公钥附件**：

```
PQ State wire format:
  lp(MaxStateBytes)  CoreBytes            // 首字节 Version == 4
  lp(60)             PrevSecret           // 0 或 60 B（12 B nonce || AES-GCM(nextSecret, prevSecret)）
  u32                len(Grants)          // 中继存全量；`GetSecurityStates` 对调用者是成员的每个 PQ 状态只返回它自己的 1 条；恢复上下文返回 0 条；配对载荷中历史状态 0 条、`head` 只含新设备的 1 条
    repeat Grant:
      lp        DeviceID
      u8        Alg = 2                   // AlgMLKEM768X25519 = 2（经典 X25519 为 1）
      lp(1120)  Enc                       // 1120 B MLKEM768X25519 enc
      lp(48)    Ciphertext                // 48 B AES-256-GCM(wrapKey, nonce, secret[32], aad)
  lp(64)             EdSignature          // 管理端 Ed25519 签名，签 "ra-pq/state-sig\x00" || stateHash[:]
  lp(3309)           PQSignature          // 管理端 ML-DSA-65 签名（ctx="ra-pq/state-sig"），消息 = stateHash[:]
  lp(1952)           AuthorityPQPub       // 可选附件：0 B 或 1952 B
  lp(1952)           RecoveryPQPub        // 可选附件：0 B 或 1952 B
```

关键不变式：
1. **`State.Hash()`**：`SHA-256("ra-pq/state\x00" || coreHash[:] || lp(PrevSecret))`。
   - 保持 `Pin.VerifyGenesis`（创世哈希即 `State.Hash()`）、`Parent` 哈希链、「链只能单调延伸」与「分叉/冲突立即停止」规则与 v3 完全一致。
   - 中继按请求设备裁剪 `Grants`（`GetSecurityStates` 对调用者是成员的每个 PQ 状态返回它自己的 1 条，使离线设备追链时能逐个打开自己的 `Grant`；调用者不是成员的状态与恢复上下文返回 0 条；配对载荷中历史状态 0 条、`head` 只含新设备的 1 条）时，**不改变 `State.Hash()` 与双签**。
2. **可选 PQ 公钥附件（取代独立内容寻址表）**：
   - `ParseState` 规定：`AuthorityPQPub` 非空时长度必须为 1952 B 且 `PQPubHash(AlgMLDSA65, AuthorityPQPub) == Core.AuthorityPQHash`；`RecoveryPQPub` 同理，不符即 `ErrInvalid`。
   - 必须携带时机：创世状态、`3 -> 4` 升级状态，以及任何 `Core.AuthorityPQHash != parent.Core.AuthorityPQHash` 或 `Core.RecoveryPQHash != parent.Core.RecoveryPQHash` 的状态转换（如管理权交接、恢复、轮换恢复码）。
   - 未变化的状态填 0 字节，验证方沿链继承已知公钥；中继与客户端本地缓存的 head 始终保留或按已知公钥池解析当前生效的 `AuthorityPQPub` / `RecoveryPQPub`。
3. **Grant 封装细节**（内容密钥不离开核心，见第 9.1 节）：
   - `info = "ra-pq/grant-hpke\x00" || accountID || 0x00 || domain[32] || u64be(epoch) || u64be(contentEpoch) || memberID || 0x00 || coreHash[32]`
   - `wrapKey = HPKE.Export("ra-pq/grant-wrap\x00", 32)`（使用 `hpke.MLKEM768X25519()` + `hpke.HKDFSHA256()` + `hpke.ExportOnly()`）
   - `nonce = HKDF-SHA256(wrapKey, nil, "ra-pq/grant-nonce\x00", 12)`（单次 `enc` 唯一对应一对一 `wrapKey`，nonce 唯一确定，不占额外字节）
   - `aad = "ra-pq/grant-aad\x00" || coreHash[32] || memberID`
   - `Ciphertext = AES-256-GCM.Seal(wrapKey, nonce, contentSecret[32], aad)`（48 B）。

### 3.4 `PQ LeaseCertificate`

经典租约保持原样（`body` 以 `"ra3/lease\x00"` 开头，单 Ed25519 签名）。PQ 账户签发带版本区分前缀 `"ra-pq/lease\x00"` 的双签租约：

```
PQ LeaseCertificate wire format:
  lp(160)   Body:                   // 实际 92 B；解析上限 160 B
              "ra-pq/lease\x00"
              [32]byte  Domain
              [32]byte  HeadHash    // 当前 head 的 State.Hash()
              u64       IssuedAt
              u64       NotAfter    // NotAfter - IssuedAt <= MaxLease (72 h)
  lp(64)    EdSignature       // Ed25519 签 Body
  lp(3309)  PQSignature       // ML-DSA-65（ctx="ra-pq/lease"）签 Body
```

总长约 3.5 KB（原经典租约上限 256 B 需提升至 4096 B，详见第 10.1 节）。

### 3.5 `PQ RecoveryStatement`

经典 `3 -> 3` 恢复语句保持 `"ra3/recovery\x00"` 与单 Ed25519 签名。PQ 账户的 `4 -> 4` 恢复语句采用 `"ra-pq/recovery\x00"` 前缀并由恢复码派生的 Ed25519 + ML-DSA-65 双签：

```
PQ RecoveryStatement wire format:
  lp(MaxStateBytes)  Body:
                       "ra-pq/recovery\x00"
                       lp        AccountID
                       [32]byte  Domain
                       [32]byte  Parent
                       lp        NewAuthorityID
                       [32]byte  NewAuthorityPQHash
                       [32]byte  NewRecoveryEd
                       [32]byte  NewRecoveryPQHash
                       lp        NewMember.ID
                       [32]byte  NewMember.EdPublic
                       [32]byte  NewMember.XPublic
                       [32]byte  NewMember.MLKemPubHash
                       u32       NewMember.Kind
                       u64       IssuedAt
                       [32]byte  StateHash      // 待安装目标状态的 State.Hash()
                       [32]byte  Nonce
  lp(64)             EdSignature     // 恢复码 Ed25519 签 Body
  lp(3309)           PQSignature     // 恢复码 ML-DSA-65（ctx="ra-pq/recovery"）签 Body
```

验证要求：
- `NewAuthorityPQHash`、`NewRecoveryPQHash` 与待安装目标 PQ 状态的对应字段及所附 PQ 公钥哈希完全一致。
- 目标 PQ 状态的 `AuthorityPQPub` 由新管理端签发并随状态附带；`parent` 的 `RecoveryPQPub` 来自链继承，用于校验 `RecoveryStatement.PQSignature`。

### 3.6 `PairApproval`、`MachineReplacementProof` 与不可逆中继操作双签

所有中继侧与归档侧的不可逆管理授权均在现有 Ed25519 签名之外增加独立可选的 `pq_signature`（仅当账户当前 head 为 `StateVersionPQ` 时必填且验签；经典 `StateVersionV3` 账户为空）：

| 对象 / RPC | 既有签名输入（不变） | 新增 PQ 签名（ML-DSA-65） | 验签公钥 |
|---|---|---|---|
| `PairApproval`（`RegisterDeviceRequest`、`ApprovePairingRequest`、`PairingPayload`） | `"remote-agent/v1/pair-approval\x00" \|\| approval` | `ctx = "ra-pq/pair-approval"`，消息 = `approval` 原字节 | 当前 head `AuthorityPQPub` |
| `MachineReplacementProof`（`proto/remoteagent/v1/local.proto:149`） | 同 `PairApproval`（`approval` 含 `replaces_device_id`） | 字段 `bytes pq_signature = 3`，同上 | 签发该替换证明时对应 epoch 的 `AuthorityPQPub` |
| `DeleteAccount`（`relay.proto:870`） | `"remote-agent/v1/delete-account\x00" \|\| accountID \|\| 0x00 \|\| state_hash[32] \|\| challenge[32]` | 字段 `bytes pq_signature = 4`，`ctx = "ra-pq/delete-account"`，消息 = 同左 | 当前 head `AuthorityPQPub` |
| `DeleteMachineRecords`（`relay.proto:867`，`security_lease.go:50`） | 新增 Ed25519 签名（字段 `2..4`），输入 = `"remote-agent/v1/delete-machine-records\x00" \|\| accountID \|\| 0x00 \|\| machine_id \|\| 0x00 \|\| state_hash[32] \|\| challenge[32]` | 字段 `bytes pq_signature = 5`，`ctx = "ra-pq/delete-machine-records"`，消息 = 同左 | PQ 账户必填 Ed + PQ 双签；经典 v3 账户仍兼容旧请求（仅带 `machine_id`），待清理版统一收紧 |

**不加双签的中继 RPC**：
- `AuthService.Login`、`RecoveryService.GetRecoveryContext`、`RecoveryService.CompleteRecovery` **不加 ML-DSA 双签**。
- 关于 `CompleteRecovery` 的代码依据（`internal/server/recovery.go:468-630`）：诚实中继在 `L507` 无条件强制 `if nowMs() < row.ready`（48 小时冷却期）；在 `L556-571` 只安装 `SubmitRecovery` 阶段已经过双签校验并持久化的 `row.state` 与 `row.statement`，调用方无法通过 `CompleteRecovery` 修改任何成员、密钥或信任根；且 `L505 / L536 / L545 / L629` 仅返回账户公钥与 `device_id`，不签发登录令牌。因此即使攻击者伪造 `CompleteRecoveryRequest.signature`（Ed25519），在诚实中继上既无法绕过 48 小时等待，也无法改变账户状态。

### 3.7 Proto 增量表（全部 additive，不升 `RelayVersion` / `PeerVersion`）

所有修改仅追加新字段与新 RPC，不删除或重编号任何现有字段；提交尾注均为 `Relay-Impact: additive`，同步更新 `internal/relayproto` 指纹金样并生成根目录、`ios`、`web` 三处代码。

#### `proto/remoteagent/v1/relay.proto`

| 位置 | 变更（精确字段号） | 用途 |
|---|---|---|
| `ClientService` | 新增 `rpc PutDevicePQKeys(PutDevicePQKeysRequest) returns (PutDevicePQKeysResponse);` | 客户端与 daemon 上报本设备自签绑定的 ML-KEM-768 公钥（及管理端可选 ML-DSA-65 公钥） |
| `PutDevicePQKeysRequest` / `Response` | `bytes mlkem_public_key = 1;`（1184 B）<br>`bytes mldsa_public_key = 2;`（0 或 1952 B）<br>`uint64 pq_bind_seq = 3;`（单调递增序号）<br>`bytes bind_signature = 4;`（设备 Ed25519 自签） | 防中继篡改与防回放的设备 PQ 公钥登记（详见第 7.2 节） |
| `Device`（`relay.proto:773`） | `bytes mlkem_public_key = 7;`<br>`bytes mldsa_public_key = 8;`<br>`uint64 pq_bind_seq = 9;`<br>`bytes pq_bind_signature = 10;` | 仅在 `ListDevicesRequest.include_pq_keys == true` 时填充，日常设备列表保持零体积增长 |
| `ListDevicesRequest`（`relay.proto:788`） | `bool include_pq_keys = 1;` | 仅升级卡、管理权交接、封装 `Grant` 时显式设为 `true` |
| `ListDevicesResponse`（`relay.proto:790`） | `bool pq_state_supported = 3;` | 中继能力宣告；旧中继不回传（默认 `false`），见第 7.3 节 |
| `RegisterDeviceRequest`（`relay.proto:42`） | `bytes approval_pq_signature = 8;`<br>`bytes device_mlkem_public_key = 9;` | PQ 账户注册新设备时附带 `PairApproval` 的 ML-DSA-65 签名，并在注册时预置设备 1184 B ML-KEM 公钥 |
| `GetRecoveryContextResponse`（`relay.proto:714`） | `map<string, bytes> member_mlkem_public_keys = 7;` | 紧急恢复返回存活成员的 ML-KEM 公钥，恢复端按 `Core.Members[*].MLKemPubHash` 校验后封装 Grant |
| `SubmitRecoveryRequest`（`relay.proto:720`） | `bytes new_authority_mlkem_public_key = 3;` | PQ 恢复提交新管理端 1184 B ML-KEM 公钥（按 `NewMember.MLKemPubHash` 校验），完成恢复时写入目录 |
| `CreatePairingRequest`（`relay.proto:123`） | `uint32 pairing_version = 2;`（0/1=经典，2=PQ）<br>`bytes initiator_public = 3;`（1216 B 临时混合 `pk_I` = `mlkemPub[1184] \|\| xPub[32]`）<br>`bytes trust = 4;`（`PairTrustDescriptor`） | 区分经典与 PQ 配对会话并在加入前公开已承诺的 `(pk_I, trust)`（`r_I` 仍保密） |
| `PeekPairingResponse`（`relay.proto:156`） | `uint32 pairing_version = 3;`<br>`bytes initiator_public = 4;`（1216 B `pk_I`）<br>`bytes trust = 5;`（`PairTrustDescriptor`） | 让加入方在 `JoinPairing` 前冻结 `(commit_I, pk_I, trust)` 并向 `pk_I` 封装 |
| `JoinPairingRequest`（`relay.proto:158`） | `bytes joiner_kem_enc = 7;`（1120 B，由加入方对 `pk_I` 封装）<br>`bytes joiner_nonce = 8;`（32 B `r_J`）<br>`bytes device_mlkem_public_key = 9;`（1184 B 长期 ML-KEM-768 公钥） | PQ 配对加入消息（`enc`、`r_J` 与新设备长期公钥在 `r_I` 揭示前固定） |
| `JoinPairingResponse`（`relay.proto:170`） | `uint32 pairing_version = 4;` | 回显协商的配对版本 |
| `RevealPairingRequest`（`relay.proto:226`） | `bytes initiator_nonce = 4;`（32 B `r_I`；同时回显既有 `initiator_public` 1216 B 与 `trust` 供中继核对与 `CreatePairing` 一致） | 第 5.2 节 Reveal 阶段揭露 `r_I` 并核验 `commit_I` |
| `GetPairingResponse`（`relay.proto:209`） | `uint32 pairing_version = 11;`<br>`bytes joiner_kem_enc = 12;`<br>`bytes joiner_nonce = 13;`<br>`bytes initiator_nonce = 14;`<br>`bytes device_mlkem_public_key = 15;` | 双方轮询获取完整 PQ 配对转录本字段 |
| `ApprovePairingRequest`（`relay.proto:235`） | `bytes approval_pq_signature = 5;` | PQ 账户审批配对的双签 |
| `DeleteMachineRecordsRequest`（`relay.proto:867`） | `bytes state_hash = 2;`<br>`bytes challenge = 3;`<br>`bytes signature = 4;`<br>`bytes pq_signature = 5;` | PQ 账户删除电脑归档记录的强认证双签（复用 `AuthService.GetChallenge` 签发的 32 B 一次性 challenge） |
| `DeleteAccountRequest`（`relay.proto:870`） | `bytes pq_signature = 4;` | PQ 账户删号双签 |

#### `proto/remoteagent/v1/remote.proto` & `local.proto`

| 文件与消息 | 新增字段 | 用途 |
|---|---|---|
| `remote.proto:333` `PairingPayload` | `bytes approval_pq_signature = 8;` | PQ 配对信封内携带 `PairApproval` 的 ML-DSA-65 签名；装入 `e2e.VersionPQ = 2` 信封 |
| `local.proto:149` `MachineReplacementProof` | `bytes pq_signature = 3;` | 归档替换证明的 ML-DSA-65 签名 |

---

## 4. 域隔离标签与 FIPS 204 上下文总表

所有新域标签统一以 `"ra-pq/"` 为前缀，与既有 `"ra3/"`、`"remote-agent/v1/"` 严格不相交；二进制定长拼接一律以 `\x00` 结尾，ML-DSA-65 的 FIPS 204 `ctx` 均不超过 255 字节且不含可变数据。

| 标签 / `ctx` | 原语 | 绑定输入 |
|---|---|---|
| `"ra-pq/pubhash/mldsa65\x00"` | SHA-256 | `pub[1952]` -> 32 B `AuthorityPQHash` / `RecoveryPQHash` |
| `"ra-pq/pubhash/mlkem768\x00"` | SHA-256 | `pub[1184]` -> 32 B `Member.MLKemPubHash` |
| `"ra-pq/core-body\x00"` | SHA-256 | `CoreBodyBytes` -> 32 B `coreBodyHash` |
| `"ra-pq/content-commit\x00"` | HMAC-SHA256 | key=`contentSecret[32]`, msg=`label \|\| coreBodyHash[32]` -> 32 B `ContentCommit` |
| `"ra-pq/core\x00"` | SHA-256 | `CoreBodyBytes \|\| ContentCommit[32]` -> 32 B `Core.Hash()` |
| `"ra-pq/state\x00"` | SHA-256 | `coreHash[32] \|\| lp(PrevSecret)` -> 32 B `State.Hash()` |
| `"ra-pq/state-sig\x00"` / ctx `"ra-pq/state-sig"` | Ed25519 / ML-DSA-65 | Ed: `label \|\| stateHash[32]`；ML-DSA: `ctx="ra-pq/state-sig"`, msg=`stateHash[32]` |
| `"ra-pq/lease\x00"` / ctx `"ra-pq/lease"` | Ed25519 / ML-DSA-65 | Ed: `Body`（已含 `"ra-pq/lease\x00"` 前缀）；ML-DSA: `ctx="ra-pq/lease"`, msg=`Body` |
| `"ra-pq/recovery\x00"` / ctx `"ra-pq/recovery"` | Ed25519 / ML-DSA-65 | Ed: `Body`（已含 `"ra-pq/recovery\x00"` 前缀）；ML-DSA: `ctx="ra-pq/recovery"`, msg=`Body` |
| `"ra-pq/recovery-ed\x00"` | HKDF-SHA256 | ikm=`recoverySeed[32]`, salt=空, info=label -> 32 B Ed25519 seed |
| `"ra-pq/recovery-mldsa\x00"` | HKDF-SHA256 | ikm=`recoverySeed[32]`, salt=空, info=label -> 32 B ML-DSA-65 seed |
| `"ra-pq/grant-hpke\x00"` | HPKE `info` | `label \|\| accountID \|\| 0x00 \|\| domain[32] \|\| u64be(epoch) \|\| u64be(contentEpoch) \|\| memberID \|\| 0x00 \|\| coreHash[32]` |
| `"ra-pq/grant-wrap\x00"` | HPKE `Export` | `Export(label, 32)` -> 32 B `wrapKey` |
| `"ra-pq/grant-nonce\x00"` | HKDF-SHA256 | ikm=`wrapKey[32]`, salt=nil, info=label -> 12 B AES-GCM nonce |
| `"ra-pq/grant-aad\x00"` | AES-256-GCM AAD | `label \|\| coreHash[32] \|\| memberID` |
| `"ra-pq/pq-bind\x00"` | Ed25519 | `label \|\| accountID \|\| 0x00 \|\| deviceID \|\| 0x00 \|\| xPub[32] \|\| u64be(pqBindSeq) \|\| lp(mlkemPub) \|\| lp(mldsaPub)` |
| ctx `"ra-pq/pair-approval"` | ML-DSA-65 | msg=`PairApproval` raw bytes（Ed 沿用 `"remote-agent/v1/pair-approval\x00"`） |
| ctx `"ra-pq/delete-account"` | ML-DSA-65 | msg=`"remote-agent/v1/delete-account\x00" \|\| accountID \|\| 0x00 \|\| stateHash[32] \|\| challenge[32]` |
| `"remote-agent/v1/delete-machine-records\x00"` / ctx `"ra-pq/delete-machine-records"` | Ed25519 / ML-DSA-65 | msg=`label \|\| accountID \|\| 0x00 \|\| machineID \|\| 0x00 \|\| stateHash[32] \|\| challenge[32]` |
| `"ra-pq/pair-commit\x00"` | SHA-256 | `label \|\| lp(pk_I[1216]) \|\| lp(trustBytes) \|\| r_I[32]` -> 32 B `commit_I` |
| `"ra-pq/pair-hpke\x00"` | HPKE `info` | `label \|\| lp(pairingID) \|\| commit_I[32] \|\| lp(pk_I[1216]) \|\| lp(trustBytes) \|\| u32be(joinerKind) \|\| lp(devEd[32]) \|\| lp(devX[32]) \|\| lp(devMLKEM[1184])` |
| `"ra-pq/pair-kem-ss\x00"` | HPKE `Export` | `Export(label, 32)` -> 32 B 临时混合共享秘密 `ss` |
| `"ra-pq/pair-transcript\x00"` | SHA-256 | `label \|\| lp(pairingID) \|\| commit_I[32] \|\| lp(pk_I[1216]) \|\| lp(trustBytes) \|\| lp(enc[1120]) \|\| u32be(joinerKind) \|\| lp(devEd[32]) \|\| lp(devX[32]) \|\| lp(devMLKEM[1184])` -> 32 B `T` |
| `"ra-pq/pair-sas\x00"` | HKDF-SHA256 | ikm=`r_I[32] \|\| r_J[32]`, salt=`T[32]`, info=label -> 4 B `[4]byte`（既有 4-emoji SAS，32-bit） |
| `"ra-pq/pair-key\x00"` | HKDF-SHA256 | ikm=`ss[32]`, salt=`T[32]`, info=`label \|\| r_I[32] \|\| r_J[32]` -> 32 B `pairKey` |
| `"ra-pq/peer-psk\x00"` | HKDF-SHA256 | ikm=`contentSecret[32]`, salt=`domain[32]`, info=`label \|\| head[32]` -> 32 B `peerwire` `psk` |

---

## 5. 抗量子配对协议（预承诺临时混合 KEM + Commit-Reveal SAS + DEFLATE）

### 5.1 设计原则与角色方向

保留配对的临时混合 KEM（`hpke.MLKEM768X25519()`）以保护 `JoinerMeta`（含设备名）和 `PairingPayload` 不受「先录后解」威胁，并严格遵守 **「每一方进入 SAS 的全部输入必须在看到对方随机数之前被承诺锁定」**：

- **发起方（Initiator）**在 `CreatePairing` 生成临时混合密钥对 `(sk_I, pk_I)`（`pk_I` 1216 B = `mlkemPub[1184] || xPub[32]`，与 Go 1.26 `hpke.MLKEM768X25519().NewPublicKey` 字节序一致）与 32 B 保密随机数 `r_I`，先计算承诺 `commit_I = SHA-256("ra-pq/pair-commit\x00" || lp(pk_I) || lp(trustBytes) || r_I)`，将 `(commit_I, pk_I, trustBytes)` 提交中继（`r_I` 严格保密）。QR 链接仍只带 `code`、`server` 与 32 B `c=commit_I`。
- **加入方（Joiner）**在 `PeekPairing` 获取并**本地冻结** `(pairing_id, commit_I, pk_I, trustBytes)`，在 `JoinPairing` 时对 `pk_I` 执行混合 HPKE `ExportOnly` 封装得到 `(enc[1120], ss[32])`（复用第 9.1 节路径），同时生成 32 B 随机数 `r_J`，**本地保留 `(enc, ss, r_J, devEd, devX, devMLKEM)`** 并发送给中继（后续绝不以 `GetPairingResponse` 覆盖本地 `enc` 或 `pk_I`）。
- **发起方（Initiator）**在 `RevealPairing` 先用 `sk_I` 解封 `enc` 验证合法性，再揭露 `r_I`（并回显 `pk_I`、`trustBytes` 供中继核对与 `CreatePairing` 一致）；加入方核对 `commit_I` 后，双方用完全相同的转录本与 `(r_I, r_J)` 派生既有长度的 **4 位 SAS Emoji（`[4]byte`，来自 `SASEmoji[256]`，32-bit，不改界面）** 与 32 B `pairKey`。

### 5.2 消息序列（PQ 配对，`pairing_version = 2`）

```
Initiator (Authority)                 Relay                        Joiner (New Device)
       |                                |                                   |
  生成临时 (sk_I, pk_I[1216])           |                                   |
  r_I <- 32B rand (保密)                |                                   |
  commit_I = H("ra-pq/pair-commit\0"    |                                   |
               || lp(pk_I) || lp(trust) |                                   |
               || r_I)                  |                                   |
       |--- CreatePairing(commit_I,     |                                   |
       |      v=2, pk_I, trust) ------->|                                   |
       |<-- (pairing_id, 8-digit code) -|                                   |
       |                (QR 链接含 code+commit_I 或手输 8 位 code)           |
       |                                |<--- PeekPairing(code) ------------|
       |                                |---- (pairing_id, commit_I, v=2,   |
       |                                |      pk_I, trust) --------------->|
       |                                |     [冻结 commit_I, pk_I, trust]  |
       |                                |     (若扫 QR 则核对 commit_I==c)  |
       |                                |     生成长期 (Ed, X, ML-KEM)      |
       |                                |     (enc, ss) = HPKE.ExportSeal(  |
       |                                |                  pk_I, info)      |
       |                                |     r_J <- 32B rand               |
       |                                |     [本地保留 enc, ss, r_J]       |
       |                                |<--- JoinPairing(code, enc[1120],  |
       |                                |      r_J, devEd, devX, devMLKEM) -|
       |                                |---- (pairing_id, commit_I, tok)-->|
       |<-- GetPairing (JOINED: enc, r_J, devEd, devX, devMLKEM) -----------|
  校验 enc[1120] 与长期公钥合法性       |                                   |
  ss = HPKE.ExportOpen(sk_I, enc, info) |                                   |
       |--- RevealPairing(pk_I, trust,  |                                   |
       |      r_I) -------------------->|                                   |
       |                                |<--- GetPairing (REVEALED: r_I) ---|
       |                                |     核对 H(frozen pk_I,           |
       |                                |      frozen trust, r_I)==commit_I |
  两边独立算 T = TranscriptHash(...)    |     两边独立算 T、SAS[4]、pairKey |
  SAS[4] = HKDF(r_I||r_J, T, "ra-pq/pair-sas\0", 4)  // 既有 4-emoji UI     |
  pairKey = HKDF(ss, T, "ra-pq/pair-key\0"||r_I||r_J, 32)                   |
       |                                |<--- GetPairing(joiner_meta 密文)--|
       |<-- GetPairing(joiner_meta) ----|     [e2e.VersionPQ=2, pairKey]    |
       |     [人类核对 4 位 SAS Emoji]   |                                   |
       |--- ApprovePairing(payload 密文, |                                   |
       |      approval, edSig, pqSig) -->|                                   |
       |                                |<--- GetPairing (APPROVED) --------|
       |                                |     解 payload(e2e.VersionPQ=2)   |
       |                                |     验链、验 ContentCommit        |
       |                                |     RegisterDevice(edSig, pqSig)  |
       |                                |<--- GetPairing(received=true) ----|
```

HPKE `info`（仅绑定 `JoinPairing` 时已确定的公开字段，不含尚未揭示的 `r_I`）：
```
info = "ra-pq/pair-hpke\x00" || lp(pairingID) || commit_I[32] ||
       lp(pk_I[1216]) || lp(trustBytes) || u32be(joinerKind) ||
       lp(devEd[32]) || lp(devX[32]) || lp(devMLKEM[1184])
```

完整转录本哈希 `T = pairTranscriptHash` 覆盖全部公开参数：
```
T = SHA-256(
  "ra-pq/pair-transcript\x00" ||
  lp(pairingID) || commit_I[32] || lp(pk_I[1216]) || lp(trustBytes) ||
  lp(enc[1120]) || u32be(joinerKind) ||
  lp(devEd[32]) || lp(devX[32]) || lp(devMLKEM[1184])
)
```

### 5.3 8 位手输码场景下的抗中间人安全性与对 `enc` 离线穷举攻击的防御

**为何不能由发起方在 `RevealPairing` 生成 `enc`（被否决的角色反转攻击）**：
若改为加入方先发 `(pk_J, r_J)`、发起方在 `RevealPairing` 时才封装 `enc = Encap(pk_J)` 并把 `enc` 纳入 `T` 和 `SAS`，则在手输 8 位码场景下存在经典离线穷举漏洞：恶意中继 `M` 在 `PeekPairing` 把 `I` 的 `commit_I` 原样转给 `J`；收到 `J` 的 `(pk_J, r_J)` 后，`M` 冒充加入方与 `I` 完成 `RevealPairing` 拿到 `(trust, r_I, enc_I)`（此时 `SAS_I` 完全确定）；随后 `M` 对 `J` 揭示同一组 `(trust, r_I)`（完全通过 `J` 冻结的 `commit_I` 校验），并在离线循环中反复生成随机 `enc_M = Encap(pk_J)` 约 $2^{32}$ 次（单次约 40 µs，并行可在配对 TTL 内完成）直到 `SAS_J == SAS_I`，从而在两侧同时持有 `pairKey` 实现完整中间人攻击。根本原因在于：承诺方在看到对方随机数后，仍保留了可自由选择的进 SAS 输入（`enc`）。

**本协议顺序如何彻底阻断该攻击（严格 $2^{-32}$ 单次在线猜测上界）**：
本顺序保证**每一方进入 `SAS` 的全部输入，都在看到对方随机数之前被密码学固定**：
1. 发起方 `I` 的全部输入 `(pk_I, trust, r_I)` 在 `CreatePairing` 经 `commit_I` 承诺锁定（SHA-256 在量子下仍有 128-bit 抗碰撞/原像安全）；`J` 在 `PeekPairing` 冻结 `(commit_I, pk_I, trust)`。
2. 加入方 `J` 的全部输入 `(enc, r_J, devEd, devX, devMLKEM)` 在 `JoinPairing` 发送并固定（且 `J` 本地保留自己的 `enc`，绝不采用中继回显的 `enc`），此时 `r_I` 尚未揭示。
3. 恶意中继 `M` 无论按哪种时序编排 `I↔M` 与 `M↔J` 两条腿：
   - 若 `M` 先与 `J` 交互，在 `PeekPairing` 发出 `commit_M` 时就锁死了 `(pk_M, trust_M, r_M_to_J)`，随后 `J` 返回随机 `(enc_J, r_J)` 立即冻死 `SAS_J`；再转去与 `I` 交互时，`M` 必须在未知 `r_I` 前提交 `(enc_M, r_M_to_I)`，只有一次盲猜机会。
   - 若 `M` 先与 `I` 交互骗出 `r_I` 冻死 `SAS_I`，再转去与 `J` 交互，`M` 必须在 `J` 生成 `(enc_J, r_J)` 前通过 `PeekPairing` 提交锁死的 `commit_M`；随后 `J` 随机选出 `r_J` 且用本地 `enc_J` 计算 `SAS_J`，`M` 无任何剩余自由度可改 `enc_J` 或 `r_M_to_J`，同样只有一次盲猜机会。
4. 若 `M` 在传输中篡改 `enc`（令 `I` 收到的 `enc_M != enc_J`），双方 `T` 不同导致 `SAS_I != SAS_J`（且 `M` 必须在得知 `r_I` 前提交 `enc_M`，无法事后重搜）。因此既有 **4 位 SAS Emoji（32-bit，`[4]byte`）** 在单次加入 + 5 分钟配对 TTL 约束下严格保持 $2^{-32}$ 防中间人上界，无需改变现有 SAS 展示长度或界面。

### 5.4 `e2e.VersionPQ = 2` 与 `PairingPayload` DEFLATE 压缩

1. **为什么升级 `e2e.Version` 而不升 `RelayVersion` / `PeerVersion`**：
   - `PairingPayload` 新增 `approval_pq_signature` 改变了信任根入组载荷结构，按项目约定须递增信封内的 `e2e.Version`。
   - 新增常量 `e2e.VersionPQ = 2`（`internal/e2e/e2e.go:29` 保留 `Version = 1` 给经典 `v3` 配对）。
   - 中继 `internal/server/services.go` 的 `checkEnvelope` 与配对处理器同时接受 `e2e.Version ∈ {1, 2}`（向后兼容增量，属于 `Relay-Impact: additive`），且**不升 `RelayVersion` 或 `PeerVersion`**；经典账户配对继续使用 `e2e.Version = 1`，PQ 账户配对强制要求 `e2e.Version == 2`（拒绝降级到 1）。
   - 说明：`e2e.Version` 仅作用于 `PAIRING` 信封，与业务信封头 `EnvelopeVersion = 3` 正交。
2. **`PairingPayload` 启用 DEFLATE 压缩（不动 `maxEnvelopeBytes = 1 MiB`）**：
   - 保持 `internal/server/server.go:83` 的 `maxEnvelopeBytes = 1 << 20`（1 MiB）不变，避免放宽中继全局信封内存上限。
   - 现有 `internal/e2e/e2e.go:162` 的 `Open` 已原生支持 `COMPRESSION_DEFLATE`（`MaxUnpacked = 64 MiB`，配对侧额外受 `MaxPairChainBytes` 限制），仅 `sealWithNonce`（`e2e.go:109`）当前硬编码 `COMPRESSION_NONE`。
   - 对 `e2e.VersionPQ == 2` 的 `PairingPayload`，在 `internal/e2e/e2e.go` 与 `clientcore/security/deflate.go` 启用确定性 `flate.DefaultCompression` 并标记 `COMPRESSION_DEFLATE`（保持 `shared/deps_test.go` 零修改，且不在其他核心路径开放压缩）。
   - **`MaxPairChainBytes` 定义为解压后的链字节上限**：从 `800 KiB`（`shared/devicesec/codec.go:34`）提升至 `4 MiB`（`4 << 20`）；中继校验压缩后的外层信封不超过 `1 MiB`。
   - **实测压缩比与大账户可配对状态数**（`shared/devicesec` 构造真实 PQ 状态链，经 `PairingPayload` protobuf 序列化后用 Go `compress/flate` `DefaultCompression` 压缩并加 16 B GCM 标签；历史状态 0 Grant、`head` 1 条新设备 Grant、每跳 3309 B ML-DSA-65 + 64 B Ed25519 + 32 B `ContentCommit` + 60 B `PrevSecret`、创世附 2×1952 B PQ 公钥，成员每跳递增 1 至 $M$ 后稳态 $M$ 成员，无 `Removed` 墓碑与恢复语句；密钥与哈希为随机内容，压缩后大小随机浮动约 ±0.5%）：

| 账户规模（成员数 $M$） | 状态数 $N$ | 解压后链大小 | DEFLATE 加密信封大小 | 占 1 MiB 比例 | 压缩比 |
|---:|---:|---:|---:|---:|---:|
| 10 | 50 | 254,987 B (0.24 MiB) | 183,554 B | 17.5% | 1.39× |
| 10 | 256 | 1,309,913 B (1.25 MiB) | 911,585 B | 86.9% | 1.44× |
| 32 | 50 | 343,251 B (0.33 MiB) | 187,648 B | 17.9% | 1.83× |
| 32 | 256 | 2,014,529 B (1.92 MiB) | 922,114 B | 87.9% | 2.18× |
| 64 | 128 | 1,326,401 B (1.26 MiB) | 474,267 B | 45.2% | 2.80× |
| 64 | 256 | 2,921,921 B (2.79 MiB) | 936,415 B | 89.3% | 3.12× |
| 128 | 128 | 1,609,281 B (1.53 MiB) | 486,942 B | 46.4% | 3.30× |
| 128 | 256 | 4,318,913 B (4.12 MiB) | 961,004 B | 91.6% | 4.49× |

**结论与边界说明**：单条 128 成员的无 Grant PQ 状态约 21.2 KB，重复的 `Core.Members` 表经 LZ77 高度压缩，压缩后的信封始终低于 1 MiB（最大一行为 91.6%）；真正的上限是解压后的 `MaxPairChainBytes = 4 MiB`：128 成员的账户在 256 条状态时链为 4.12 MiB，**超出该上限，配对会被拒绝**，实测 128 成员时最多可配对 **250 条状态**（251 条为 4,213,068 B 起超限）；64 成员及以下在 `MaxPairStates = 256` 内都不触及它。账户含 `Removed` 墓碑或恢复语句（每条恢复语句另附约 3.4 KB 恢复签名）时可配对的状态数更少。超出时按既有策略拒绝配对，需重建账户或等待未来的状态检查点方案，不放宽上限。

---

## 6. `peerwire` 抗量子加强（仅叠加 `psk`，不做每设备对静态 ML-KEM）

### 6.1 方案判断与理由

**选择：只叠加内容时期派生的 `psk`，不叠加对对方静态 ML-KEM 公钥的封装。**

理由：
1. 在叠加由当前 `ContentSecret`（经混合 HPKE 分发）派生的 `psk` 之后，外部窃听者与不可信中继即使拥有量子计算机，既无法解开 `Grant` 得到 `ContentSecret`，也无法求得 `psk`，因此无法解密任何 `peerwire` 包。
2. 额外叠加一次对对方静态 ML-KEM 公钥的封装，唯一增加的安全收益是「防范已被攻破的同账户其他成员设备 + 量子计算机」窃听另两台设备之间的点对点通道——而「被攻破的成员设备 + 量子计算机」已明确不在第 1.2 节威胁范围内。
3. 省去静态 ML-KEM 封装可保持 `peerwire` 握手零额外包大小、零额外状态缓存，且完全不触碰 `direct.Identity`、`Coordinator` 和 `dhCache`。

### 6.2 精确实现位置（`shared/peerwire/codec.go`）

`shared/peerwire/codec.go` 现有结构：调用方把静态 X25519 得到的 32 B `shared` 传入 `Codec.Prepare` / `Codec.openShared`，内部仅在两处调用 `KDF(shared, w.wrapInfo(...))` 与 `KDF(shared, w.bodyInfo(c))`（分别位于 `codec.go:288, 295` 与 `codec.go:367, 404`）。`Codec` 本身已按账户 `head` 重建。

修改方式：
- 扩展签名 `NewCodec(account string, domain, head [32]byte, epoch, protocol uint64, pq bool, psk []byte) (*Codec, error)`，由 `pq` 显式表达已验证的 `head` 是否为 PQ 状态，不用变参：
  - 经典 `StateVersionV3` 账户传 `pq=false`、`psk=nil`，保持原 `IKM = shared[32]`；经典账户传入 `psk` 返回错误。
  - `StateVersionPQ` 账户传 `pq=true` 与 32 B `psk = HKDF-SHA256(ikm=contentSecret, salt=domain[:], info="ra-pq/peer-psk\x00" || head[:], 32)`，存储在 `Codec.psk`（32 B 拷贝）；`psk` 缺失或长度不为 32 一律返回错误，不会静默退回经典 codec。
  - 调用方在 PQ `head` 的内容密钥尚未解锁时不建 codec（直连拒绝），解锁后再建；daemon 侧在取不到 `psk` 时同样拒绝。
- 仅在 `Codec.Prepare`（`L288, L295`）与 `Codec.openShared`（`L367, L404`）四行调用处，使用辅助方法 `w.ikm(shared)`：当 `len(w.psk) == 32` 时返回 64 B `shared || w.psk`，否则返回 `shared`。
- `direct.Identity`、`Coordinator`、`dhCache` 零改动。

### 6.3 文档约定同步（`docs/transport.md:318`）

同步改写 `docs/transport.md:318` 原有「不用共享内容密钥」表述为：

> `peerwire` 始终保留设备对静态 X25519 共享秘密以隔离同账户其他成员的经典窃听；在 PQ 状态下，将当前内容时期密钥派生的 `psk`（经域隔离标签 `"ra-pq/peer-psk\x00"` 与当前 `head` 绑定）**叠加而非替代**静态 X25519 输入 KDF（`IKM = shared || psk`），以在不引入成员间额外 KEM 握手的前提下抵御外部/中继的量子先录后解。

---

## 7. 原地迁移状态机、能力协商与启动验链

### 7.1 禁止清库的原地存储扩展

严格遵守「升级不丢安全身份与持久状态」，以下版本号**全部保持原值，不递增、不清库**：

- **daemon SQLite（`internal/deviceauth/endpoint.go:25, 628`）**：`storageVersion = 4` 严格相等检查不动。原地通过 `CREATE TABLE IF NOT EXISTS security_pq (id INTEGER PRIMARY KEY CHECK (id = 1), mlkem_seed BLOB NOT NULL, pq_bind_seq INTEGER NOT NULL DEFAULT 0, authority_pq_pub BLOB, recovery_pq_pub BLOB)` 伴生表扩展；既有 `states` 表 `state BLOB` 与 `recovery` 表原样存 PQ 字节。
- **clientcore 持久化编解码（`clientcore/security/store_codec.go:21`）**：`storeCodecVersion = 4` 不变。
  - `PersistedRecord` 已有第一个无标签可选尾段 `PendingRemoveDeviceIDs`（`store_codec.go:338-344, 376-384`，格式为 `u32(rc) + rc × str`，通过 `len(br.b) > 0` 判断）。
  - 为避免歧义，新增**第二个可选尾段（PQ 扩展段）**的布局与顺序约定如下：
    1. 当 `PendingRemoveDeviceIDs` 非空时：先写 `u32(len(PendingRemoveDeviceIDs))` 与各 ID；若紧随其后需要写 PQ 扩展段，再写 PQ 扩展段。
    2. 当 `PendingRemoveDeviceIDs` 为空、但需要写 PQ 扩展段（例如已有本机 ML-KEM 公钥或 `PQBindSeq > 0`）时：先写占位的 `u32(0)`，再写 PQ 扩展段。
    3. PQ 扩展段以 1 字节版本标签开头：`u8(1) || lp(1184)(DeviceMLKemPub) || lp(1952)(AuthorityMLDSAPub) || u64be(PQBindSeq) || u64be(PQBindUploadedSeq)`（本机 ML-KEM 公钥、本机管理端 ML-DSA 公钥、本机 `pq-bind` 序号与已上传到中继的序号；两个公钥字段可为空）。链上的管理端与恢复 ML-DSA 公钥不存这里，启动验链时沿状态附件重新解析。
    4. 读取端逻辑：当 `len(br.b) > 0` 时读 `rc := br.u32()`；若 `rc == 0 && len(br.b) == 0` 视为损坏（`errStoreCorrupt`）；否则读 `rc` 个 `PendingRemoveDeviceIDs`；之后若仍有剩余字节（`len(br.b) > 0`），按标签 `u8(1)` 解码 PQ 扩展段，未知标签或多余尾字节一律 `errStoreCorrupt`。
    5. 兼容性语义：新客户端无缝读取旧记录（无尾段或仅尾段 1）；若用户人为将客户端降级回旧版，旧版遇到 `rc == 0` 或多出尾段字节会按损坏 fail-closed 处理，只保证前向兼容。
  - `PersistedPendingOp`（`CreateDraft` / `RecoveryDraft` / `PairDraft`）和 `PersistedJoinCandidate` 同理：仅在结构末尾通过 `len(br.b) > 0` 读取可选 PQ 字段（如候选设备 `MLKemPublic`、`MLKemSlot`、`MLDSASlot`、`RecoveryPQPub`），并将 `store_codec.go` 中读取 `Lease` 的 `br.lp(512)`（`L359, L584`）放宽至 `br.lp(4096)`、将 `storeMagicCand` 上限 `4096`（`L713`）放宽至 `8192`。
- **server SQLite（`internal/server/store.go:147`）**：`schemaVersion = 6` 不变；沿用 `task_owned_sessions` 既有伴生表模式通过 `CREATE TABLE IF NOT EXISTS` 新增 `device_pq_keys`（存 `mlkem_public_key`、`mldsa_public_key`、`pq_bind_seq`、`pq_bind_signature`）与 `pairing_admission_pq`（存 `pairing_id` 与 `pq_signature`）；内存态 `pairing` 结构扩展 PQ 字段；`security_states` 表保持原 `state BLOB` 与 `recovery BLOB` 不变。

### 7.2 设备 PQ 公钥自签绑定与防回放（`pq-bind`）

设备升级到能力版后，若尚未生成本机 ML-KEM-768 密钥，立即在本地壳生成 64 B seed 并持久化，派生 1184 B `mlkemPub`（管理端客户端或交接候选端同时生成 32 B ML-DSA-65 seed 与 1952 B `mldsaPub`）。随后调用 `ClientService.PutDevicePQKeys` 上报：

- 递增本地持久化的单调序号 `pq_bind_seq`（从 1 开始，每次更换密钥 +1）。
- 用设备现有长期 Ed25519 私钥签：
  `"ra-pq/pq-bind\x00" || accountID || 0x00 || deviceID || 0x00 || xPub[32] || u64be(pqBindSeq) || lp(mlkemPub) || lp(mldsaPub)`
- **中继校验**：验签通过且 `pq_bind_seq > stored_pq_bind_seq`（同 `pq_bind_seq` 且公钥字节完全一致时幂等返回成功；`pq_bind_seq < stored_pq_bind_seq` 或同序号但公钥不同时拒绝 `FailedPrecondition`）。这防止中继回放旧绑定导致管理端写入旧 `MLKemPubHash`、进而触发该设备安装 PQ 状态时 fail-closed。
- **已接受的拒绝服务（不做本机序号存储）**：客户端不持久保存「上次见到的 `pq_bind_seq`」。恶意中继可以回放一份成员早先、仍带有效自签的旧绑定；管理端据此写入旧 `MLKemPubHash` 后，该成员安装新状态时自检不符而 fail-closed，即被锁在账户之外，需移除后重新配对。这只造成可用性损失，不泄露密钥，也不能让攻击者获得任何成员身份，因此不为它新增本机序号存储，也不加挑战应答。
- **管理端校验**：升级卡与封装 `Grant` 调用 `ListDevices(include_pq_keys=true)` 获取成员公钥后，必须核对每台设备的 `pq_bind_signature` 与当前 `State.Core.Member(id).EdPublic`、`XPublic` 一致，（序号单调性由中继强制，客户端不再另存序号，见上一条）。

### 7.3 旧中继能力协商与退避

针对自部署旧中继尚未升级的场景：
1. `ListDevicesResponse` 新增 `bool pq_state_supported = 3;`。新中继固定返回 `true`；旧中继不认识该字段，proto 解码默认 `false`。
2. 设备调用 `PutDevicePQKeys` 时，中继返回 `Unimplemented`，或返回不带中继错误详情的 `NotFound` 时，判定「中继不支持 PQ」（旧中继对未注册的方法由生成的 Connect 处理器回 `http.NotFound`，即 HTTP 404，客户端映射为 `NotFound`；新中继的应用层 `NotFound` 一定带错误详情，不下此结论；其他失败可能是暂时的，同样不下此结论）；客户端与 daemon 判定一致；此后客户端与 daemon 停止重试，直到网络代次（`network_generation`）变化或重新建立连接后才重新探测一次（避免无限重试风暴）。
3. 管理端升级卡的「就绪」判定同时要求：
   - `pq_state_supported == true`（否则卡片置灰并提示「中继尚未升级到支持抗量子加密的版本」）；
   - 当前账户所有在线/成员设备均已上报合法自签的 `mlkem_public_key`（离线未升级设备列在未就绪列表中，允许管理端在卡片内直接触发移除）；
   - 当前无其他进行中的安全操作（`PendingOperation`、进行中的恢复冷却期）；也没有其他客户端已发布的管理权交接 offer（offer 不含 PQ 公钥，升级卡显示原因并不提供升级入口，工作流同样拒绝）。

### 7.4 `VerifyTransition` 独立分支与 `MLKemPubHash` 轮换语义

现有 `shared/devicesec/state.go` 的 `VerifyTransition` 中，`membershipDelta` 在无成员增删换时返回 `ErrInvalid`，且同 `ContentEpoch` 分支禁止 `PrevSecret`。因此新增一条**独立的 `3 -> 4` PQ 升级转换分支**，并严格定义 `4 -> 4` 规则：

1. **版本单调性**：只允许 `3 -> 3`、`3 -> 4`、`4 -> 4`；**硬拒绝 `4 -> 3` 与任何其他版本号**。
2. **`3 -> 4`（PQ 升级转换）校验规则**：
   - 必须无 `RecoveryStatement`（`recovery == nil`；经典账户的恢复仍走 `3 -> 3`，升级与恢复不可合并在同一跳）。
   - `next.Core.Epoch == parent.Core.Epoch + 1`，`next.Core.Parent == parent.Hash()`。
   - `next.Core.AuthorityID == parent.Core.AuthorityID`，`next.Core.Removed` 与 `parent.Core.Removed` 完全一致。
   - 成员集合 `ID`、`Kind`、`EdPublic`、`XPublic` 与 `parent` 一一完全相等，且每个成员在 `next` 中均填有非零 `MLKemPubHash`。
   - `next.Core.ContentEpoch == parent.Core.ContentEpoch + 1`，且 `len(next.PrevSecret) == 60`（必填，用于平滑解密升级前历史会话密钥）。
   - `next.Core.RecoveryEd != parent.Core.RecoveryEd`（强制轮换为新 PQ 恢复码），且 `next.AuthorityPQPub`（1952 B）与 `next.RecoveryPQPub`（1952 B）均必须附带且哈希与 `Core` 匹配。
   - **双重授权验证**：`next.EdSignature` 通过 `parent` 管理端 Ed25519 公钥（与 `next` 相同）验证，**且** `next.PQSignature` 通过 `next.AuthorityPQPub` 验证（自证管理端已实际持有对应 ML-DSA-65 私钥）。
3. **`4 -> 4` 成员变更与 `MLKemPubHash` 轮换语义**：
   - 在 `membershipDelta` 中，同一 `Member.ID` 且 `EdPublic`、`Kind` 不变时，若 `nm.XPublic != m.XPublic || nm.MLKemPubHash != m.MLKemPubHash`，统一计为一次单设备密钥轮换（`rotated++`），以完整支持 `existingRepair`（重新配对保留设备 Ed25519、同时更换 X25519 与 ML-KEM-768 公钥）场景。
   - 当 `rotated > 0` 且无成员移除时，允许提升 `ContentEpoch`（带 `PrevSecret`）或仅重封装新成员密钥，遵循现有 `ContentEpoch` 与 `PrevSecret` 不变式。
   - 恢复密钥轮换（同 `ContentEpoch`、成员不变）必须同时改变 `RecoveryEd` 与 `RecoveryPQHash`；只改其一一律拒绝。
   - 管理权交接（`AuthorityID` 变化，`ContentEpoch + 1`、带 `PrevSecret`、旧管理端被移出成员）必须同时改变 `RecoveryEd`、`RecoveryPQHash` 与 `AuthorityPQHash`，且新管理端 ML-DSA 公钥随状态附带；新管理端的 ML-DSA 公钥只取自其用内容密钥加密的交接 offer（`DeviceMeta.handoff_authority_pq_pub`），旧管理端不采用中继设备目录里的同名字段。
   - `4 -> 4` 常规转换由 `parent` 管理端的 Ed25519 + 继承的 `AuthorityPQPub` 双签验证；`4 -> 4` 恢复转换由 `parent` 恢复端的 `RecoveryEd` + 继承的 `RecoveryPQPub` 验证 `PQ RecoveryStatement`，并由新管理端的 Ed25519 + `next.AuthorityPQPub` 验证 `next` 状态。

### 7.5 升级流程与设备安装自检

- **新账户**：在支持 PQ 的中继上直接以 `StateVersionPQ = 4` 创世，生成带 `0b0001` 版本位的 PQ 恢复码、签发首个 PQ 租约。
- **存量账户升级**：管理端在「设置 › 账户安全」满足第 7.3 节就绪条件后，点击「升级到抗量子加密」-> 复用现有恢复码轮换 UI 与 `PendingOperation` 持久草稿，生成新 PQ 恢复码并要求用户确认离线保存 -> 原子签发 `3 -> 4` 转换状态（轮换 `ContentEpoch` 并封装全员 ML-KEM 混合 `Grant`、携带 60 B `PrevSecret`）与首个 PQ `LeaseCertificate` -> 推送中继。
- **设备安装自检（fail-closed）**：任何成员设备（客户端或 daemon）在应用 `StateVersionPQ` 状态时，必须校验 `Core.Member(selfID).MLKemPubHash == PQPubHash(AlgMLKEM768, selfMLKemPub)`；若不匹配，立即拒绝安装该状态并置入安全停机提示（防止被恶意替换公钥或旧绑定回放后静默降级）。

### 7.6 启动验链优化（哈希链 + `head` 单跳验签）

`clientcore/security/store_codec.go` 现有 `parseAndVerifyChain` 每次启动都会从创世状态逐跳重验全链签名。改为按来源区分验证强度：

- **来自网络同步（`GetSecurityStates`）、配对（`PairingPayload`）或恢复上下文（`GetRecoveryContext`）的状态**：始终执行**全量验证**（每一跳的 `Parent` 哈希、`VerifyTransition`、Ed25519 + ML-DSA-65 双签、以及目标状态的 `ContentCommit`）。
- **本地已验证并持久化的记录（启动加载 `PersistedRecord`）**：执行 **「全链哈希链检查 + `head` 验签」**：
  1. 校验 `Pin.VerifyGenesis(states[0])` 与每跳 `states[i].Core.Parent == states[i-1].Hash()` 及版本单调性（纯 SHA-256 哈希链，毫秒级，确保本地存储未被截断或篡改中段）；
  2. 沿链收集各跳附带的 `AuthorityPQPub` / `RecoveryPQPub`，验证 `head` 状态的 Ed25519 + ML-DSA-65 双签与 `LeaseCertificate` 双签，并校验本设备 `MLKemPubHash`；
  3. 之后从网络拉取到的**增量状态**继续走全量逐跳验证。

---

## 8. 防降级规则总表

| 攻击面 | 攻击手法 | 防御规则与执行位置 |
|---|---|---|
| 状态链版本回退 | 中继或攻击者提交 `4 -> 3` 状态转换 | `devicesec.VerifyTransition` 与中继 `PutSecurityState` 均硬拒绝 `next.Version < parent.Version` |
| 恢复码降级 | 量子中继对 PQ 恢复请求返回 `NotFound` 或伪造 `v3` 经典链 | 恢复码末尾 4 bit 携带版本位 `0b0001`；PQ 恢复码**永不回退 `v3`**，见 `head.Version == 3` 或 `NotFound` 直接硬拒绝（`recovery_code.go`、`clientcore/security`） |
| 租约降级 | 对 PQ 账户回放或伪造经典单签 `"ra3/lease\x00"` 租约 | `head.Version == 4` 时只接受 `"ra-pq/lease\x00"` 双签租约；`FloorMs` 与 `HeadEpoch` 单调不减 |
| `Grant` 替换 | 中继用成员公钥封装随机密钥替换某成员 `Grant` | 成员解封装后强制核对 `Core.ContentCommit == HMAC(secret, "ra-pq/content-commit\x00" \|\| coreBodyHash)` |
| `pq-bind` 旧公钥回放 | 中继回放成员早先的 `PutDevicePQKeys` 使管理端写入旧 `MLKemPubHash` | `pq-bind` 带单调递增 `pq_bind_seq` 与 `xPub`；中继拒收更小序号，成员安装状态时自检 `MLKemPubHash` 不符即 fail-closed。中继本身回放旧绑定只会让该成员被锁在外（需移除后重新配对），客户端不另存序号，作为已接受的拒绝服务（见 7.2） |
| 配对信封降级 | PQ 账户配对中继篡改 `pairing_version` 或注入 `e2e.Version = 1` 信封 | PQ 账户配对强制 `pairing_version == 2` 与 `e2e.Version == 2`，`commit_I` 与 `T` 绑定完整转录本 |
| 不可逆操作绕过 | 量子攻击者伪造 Ed25519 调用 `DeleteAccount` / `DeleteMachineRecords` / `RegisterDevice` | PQ 账户下三者全部强制校验管理端 Ed25519 + ML-DSA-65 双签与一次性 challenge / nonce |
| `peerwire` 去 `psk` 降级 | 中间人迫使 PQ 账户两端退回无 `psk` 的经典 KDF | `NewCodec` 由已验证的当前 `head` 状态版本决定：`StateVersionPQ` 必须同时给出 32 B `psk`，缺失即报错，内容密钥未解锁时调用方不建 codec |

---

## 9. 私钥托管边界与壳接口

### 9.1 内容密钥永不离开 Go 核心（`ExportOnly` 效果边界）

现有架构采用「externalized DH」，壳只保管私钥并返回协商出的共享材料，内容密钥 `ContentSecret` 永不跨越核心-壳边界。PQ 改造严格延续这一边界：

- 壳侧（`corebind`、Android `SecurityExecutor`、iOS `SecurityExecutor`、Web `security-executor.ts` + `corewasm`）通过 `hpke.MLKEM768X25519()` + `hpke.ExportOnly()` 仅执行两类原语效果：
  - **`HPKEExportSeal(recipientXPub[32], recipientMLKemPub[1184], info, exportLabel) -> (enc[1120], exportedKey[32])`**（纯公钥操作，也可直接在核心内经由 `corebind`/`corewasm` 网关执行，无需接触本地私钥）；
  - **`HPKEExportOpen(xSlot, mlkemSlot, enc[1120], info, exportLabel) -> exportedKey[32]`**（在私钥持有侧组装 `hpke.NewHybridPrivateKey(xKeyExchanger, mlkemDecapKey)`，调用 `Recipient.Export(exportLabel, 32)`，**仅返回 32 B 一次性派生密钥 `wrapKey` 或 `ss`**）。
- **核心内部封装/解封装**：`shared/devicesec` 提供 `BuildGrantWithWrapKey` 与 `OpenGrantWithWrapKey`，使用返回的 `wrapKey` 派生 12 B nonce 并在核心内执行 `AES-256-GCM` 加解密 `ContentSecret[32]`。因此无论 Grant 还是配对，**`ContentSecret` 永远留在 Go 核心内，不穿过壳 API 或跨语言桥**。
- **配对完全复用同一路径**：配对调用同一 `Export` 接口，仅将 `exportLabel` 换为 `"ra-pq/pair-kem-ss\x00"`。

### 9.2 各端私钥存储方案

| 端 | X25519 / Ed25519（既有） | 新增 ML-KEM-768 私钥（64 B seed） | 新增 ML-DSA-65 私钥（32 B seed，仅管理端 / 交接候选） | 运算位置 |
|---|---|---|---|---|
| **daemon (Go)** | `security-v4.db`（`0600` 权限） | 同库原地加列 `mlkem_seed` | 不生成（普通成员只验签） | Go `internal/deviceauth` |
| **Android** | Android Keystore AES-GCM 加密的密钥文件 | 同机制存入 Keystore 加密密钥文件（按 slot ID 索引） | 同机制存入 Keystore 加密密钥文件 | Go `corebind`（`gomobile`），X25519 与 seed 均由 Keystore 解密后传入或经接口回调 |
| **iOS** | Keychain（最低系统仍 iOS 17，不依赖 iOS 26 CryptoKit） | 同 Keychain 项族（`kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly`） | 同 Keychain 项族 | Go `corebind`（XCFramework） |
| **Web (PWA)** | 不可导出 WebCrypto 密钥 + AES-GCM 封装存 IndexedDB | 沿用现有「不可导出 AES-GCM 封装密钥加密 64 B seed 存 IndexedDB」模式 | 同模式加密 32 B seed 存 IndexedDB | 解封后的 seed 在 `corewasm` 内存内完成 `hpke.NewHybridPrivateKey` / `mldsa65.NewKeyFromSeed` 运算，用后清零；`sw-notify.ts` 不加载 ML-DSA 私钥；ML-KEM 种子仅在核心确需混合运算（PQ 账户的 `Grant`）时才解封、用后清零，v3 账户与不需要时不解 |

> 同步写入 `docs/architecture.md` 安全一节：明确说明网页端因 WebCrypto 尚无原生不可导出 ML-KEM / ML-DSA API，其后量子私钥采用「浏览器不可导出 AES-GCM 包装密钥加密种子存 IndexedDB，运算在 Go wasm 内存内完成」的模式，与原生端硬件 Keystore/Keychain 托管的差异。

---

## 10. 上限常量、体积实测与性能预算

### 10.1 上限常量修改表（全部按当前源码核对）

| 常量 / 位置 | 现值 | 新值 | 理由 |
|---|---|---|---|
| `internal/deviceauth/endpoint.go:25` `storageVersion` | `4` | **`4`（不变）** | 严格相等检查（`L628`）；原地 SQLite 加列，禁止清库 |
| `clientcore/security/store_codec.go:21` `storeCodecVersion` | `4` | **`4`（不变）** | 原地追加第二个可选尾段（第 7.1 节），禁止清库 |
| `shared/devicesec/codec.go:22` `Version` | `3` | 拆为 `EnvelopeVersion = 3`、`StateVersionV3 = 3`、`StateVersionPQ = 4` | 信封头保持 3，状态区分经典 3 与 PQ 4 |
| `shared/devicesec/codec.go:25` `MaxStateBytes` | `64 << 10` (64 KiB) | `256 << 10` (256 KiB) | 128 成员全量 PQ `Grant`（128 × ~1.2 KB ≈ 155 KB）+ Core（~18 KB）+ 双签与双 PQ 公钥（~7.3 KB）≈ 181 KB；`MaxStateBytes` 同时也是 `PutSecurityState` 单态与 `RecoveryStatement` 上限 |
| `shared/devicesec/codec.go:26` `MaxHeaderBytes` | `1024` | **`1024`（不变）** | 业务信封头热路径零变化 |
| `shared/devicesec/codec.go:33` `MaxPairStates` | `256` | **`256`（不变）** | 配合 DEFLATE 压缩与无 Grant 历史状态，64 成员及以下可达 256 态；128 成员受 `MaxPairChainBytes` 限制最多 250 态（见 5.4） |
| `shared/devicesec/codec.go:34` `MaxPairChainBytes` | `800 << 10` (800 KiB) | `4 << 20` (4 MiB，**解压后上限**) | 按解压后 4 MiB 限流防炸弹；实测 128 成员 256 态解压后 4.12 MiB 超出该上限，128 成员时最多可配对 250 态（见 5.4） |
| `shared/devicesec/lease.go:41, 45, 46` `ParseLease` 硬编码 | 总长 `256`、body `128`、sig `64` | 经典保持原值；PQ 租约解析上限：总长 `4096`、body `160`、Ed sig `64`、PQ sig `3309` | PQ 租约 body 实际 92 B，含 3309 B ML-DSA-65 签名后总长约 3.5 KB |
| `shared/devicesec/approval.go:68` `VerifyPairApproval` | `len(raw) > 1024` | `raw` 保持 `1024`；新增独立 `pqSig` 参数校验 `len == 3309` | `PairApproval` proto 本体不变，仅附加独立 3309 B 签名 |
| `clientcore/security/store_codec.go:29` `maxStoreBlobBytes` | `2 << 20` (2 MiB) | `6 << 20` (6 MiB) | 本地持久化全链最多 256 条 PQ 状态（无多余 Grant，约 1.3–4.1 MiB）+ 租约与扩展尾段 |
| `clientcore/security/store_codec.go:359, 584` `Lease` 读取上限 | `br.lp(512)` | `br.lp(4096)` | 容纳 3.5 KB PQ 租约 |
| `clientcore/security/store_codec.go:713` `storeMagicCand` 上限 | `4096` | `8192` | `PersistedJoinCandidate` 需额外保存 1184 B `MLKemPublic` 与临时密钥槽位 |
| `internal/server/server.go:83` `maxEnvelopeBytes` | `1 << 20` (1 MiB) | **`1 << 20`（不变）** | `PairingPayload` 启用 DEFLATE 后 256 态压至 < 1 MiB，无需扩大中继全局信封上限 |
| `internal/server/server.go:91` `maxAuthRequestBytes` | `16 << 10` (16 KiB) | **`16 << 10`（不变）** | `RegisterDeviceRequest` 新增 3309 B 签名后总长 ~5 KB，远低于 16 KiB |
| `internal/server/server.go:92` `maxPairingRequestBytes` | `2 << 20` (2 MiB) | **`2 << 20`（不变）** | 配对消息最大为 1 MiB 压缩信封 + 3.3 KB 签名，远低于 2 MiB |
| `internal/server/security_state.go:23` `maxSecurityBatchBytes` | `3 << 20` (3 MiB) | **`3 << 20`（不变）** | 单批最多 `maxSecurityStates = 8` 条；每条 ≤ 256 KiB，8 条理论最大 2 MiB < 3 MiB |
| `scripts/core/build.sh` `WASM_BROTLI_BUDGET` | `4,570,000` B | `4,990,000` B | 实际产物 `4,896,800 B`（见 10.2） |

### 10.2 `core.wasm` 体积实测与首屏 / SW 影响

使用与 `scripts/core/build.sh` 完全一致的构建与压缩参数（Go 1.26.12 `GOOS=js GOARCH=wasm`、`-trimpath`、`-gcflags="github.com/Lewin671/remote-agent/...=-l"`、`-ldflags="-s -w"`、`wasm-opt -O1`、`brotli -q 6 --lgwin=24` 与生产静态分发 `brotli -q 11 --lgwin=24`，`circl v1.6.5`）在当前仓库基线上实测 4 组构建：

| 构建变体 | 未优化 wasm | `wasm-opt -O1` | Brotli q6（CI 预算口径） | 相对基线 (q6) | Brotli q11（CDN 实际传输） | 相对基线 (q11) |
|---|---:|---:|---:|---:|---:|---:|
| **(A) 当前基线 (`HEAD`)** | 31,028,254 B | 29,683,218 B | **4,457,828 B** | — | 3,772,688 B | — |
| **(B) + `crypto/hpke` + `crypto/mlkem`** | 31,959,409 B | 30,582,453 B | **4,683,396 B** | **+225,568 B (+220.3 KiB, +5.06%)** | 3,985,586 B | +212,898 B (+207.9 KiB) |
| **(C) + `circl/sign/mldsa/mldsa65`** | 31,593,530 B | 30,231,243 B | **4,578,356 B** | **+120,528 B (+117.7 KiB, +2.70%)** | 3,891,179 B | +118,491 B (+115.7 KiB) |
| **(D) 完整引入（B + C）** | 32,524,552 B | 31,130,387 B | **4,799,302 B** | **+341,474 B (+333.5 KiB, +7.66%)** | 4,080,047 B | **+307,359 B (+300.2 KiB, +8.15%)** |

**体积归因与裁剪评估**：
1. 已核查 `go list -deps` 传递依赖图，**没有**误将 native 专用包（如 `database/sql`、`webrtc`、`net/http` 等）链入 `core.wasm`。
2. `crypto/hpke` 带来 +220 KiB 的根因在 Go 1.26 标准库 `crypto/hpke/pq.go:45-84`：包级全局变量初始化了 `mlkem768P256`（拉入 `crypto/ecdh.P256()` / `nistec`）与 `mlkem1024P384`（拉入 `P384` 与 `mlkem-1024`），导致链接器无法死代码消除（DCE）未使用的曲线与参数集；`circl/sign/mldsa/mldsa65` 带来 +118 KiB 的根因是 FIPS 204 实现及其引入的 `encoding/asn1` 与 `circl/internal/sha3`。
3. 遵循「不自写、不 fork 密码学原语」硬约束，**无法在不违反该约束的前提下进一步缩减这部分标准库/circl 链接体积**。待未来 Go 标准库公开 `crypto/mldsa` 并复用内置 `crypto/sha3` 后，`mldsa65` 增量有望自然回落。
4. 合入全部业务代码后的能力版实际产物（`scripts/core/build.sh web`，brotli q6）为 `4,896,800 B`（清理前基线 `18a5ad343` 实测 `4,902,901 B`），因此 `WASM_BROTLI_BUDGET` 维持 `4,990,000 B`（`scripts/core/build.sh`，随之调整的 Android、iOS 上限与原因见 [architecture.md 体积与性能预算](architecture.md#体积与性能预算)）。
5. **清理版瘦身实测**（退役 v3 写入路径、`e2e.Version = 1` 配对、`0b0000` 经典恢复码、非 PSK `peerwire` 与 v3→v4 升级状态机/升级卡，仅保留已升级 v4 账户的历史 v3 前缀只读验链与回溯解密，递增 `RelayVersion=18`、`PeerVersion=19`）：
   - Web `core.wasm`（brotli q6）：`4,902,901 B -> 4,866,490 B`（`-36,411 B` / `-0.74%`，预算 `4,990,000 B`）
   - Android `jni/arm64-v8a/libgojni.so`：`16,056,400 B -> 15,942,224 B`（`-114,176 B` / `-0.71%`，预算 `16,350,000 B`）
   - iOS `Corebind.xcframework`（`ios-arm64`）：`21,884,336 B -> 21,716,928 B`（`-167,408 B` / `-0.76%`，预算 `22,300,000 B`）

**首屏加载与 Service Worker 影响评估**：
- **冷启动 / 新版本发布首次加载**：`web/vite.config.ts` 将 `core.wasm` 拆分为两个 ≤16 MiB 的内容哈希分片并行下载并走 `WebAssembly.instantiateStreaming`。实际经 CDN（brotli q11）多下载约 **+300 KiB**（在 4G / 家庭宽带下约增加数十毫秒，且首屏静态壳 HTML/CSS/JS 不受影响）。
- **日常热启动**：网页版将内容哈希分片缓存在浏览器 `SHELL_CACHE` 中，热启动 **0 字节网络增量**；wasm 模块体积增加 +4.9%（`29.7 MiB -> 31.1 MiB`），浏览器流式编译耗时变化待实测确认。
- **Service Worker 推送唤醒（`web/src/sw-notify.ts`）**：推送解密热路径零变更，SW 从本地 `SHELL_CACHE` 命中缓存且不加载 ML-DSA 私钥；ML-KEM 种子只在核心确需混合运算时才解封（v3 账户不解），无网络增量。

### 10.3 运行时计算开销预算

| 操作 | 触发频率 | 预计延迟（原生 / WASM） | 说明 |
|---|---|---|---|
| 业务消息 / 终端帧 / 推送 | 高频热路径 | **0 变化** | 完全不涉及后量子原语 |
| 启动加载本地已验证记录 | 每次启动 | **待实测**（SHA-256 链 + 1 次 ML-DSA-65 验签 + 1 次租约 ML-DSA-65 验签） | 避免从创世逐跳重验全链 ML-DSA |
| 单次 `Grant` 解封装（`MLKEM768X25519`） | 仅内容时期轮换时 | **待实测** | 极低频 |
| 128 成员全量封装 `Grant` | 仅移除成员 / PQ 升级时 | **待实测** | 极低频（由管理端执行） |
| 配对 `Reveal` / `Join` 混合 KEM | 仅添加新设备时 | **待实测** | 单次操作 |

---

## 11. 测试向量、负向测试与 E2E 策略

### 11.1 确定性测试向量与核心单测（优先 `testing/synctest` / 固定时钟）

1. **原语与编解码金样（`shared/devicesec`、`clientcore/pqverify`）**：
   - `PQPubHash`、`CoreBodyHash`、`ContentCommit`、`Core.Hash()`、`State.Hash()` 跨端一致性向量；
   - `PQ State` 裁剪 `Grants`（全量 vs 仅本设备 1 条 vs 0 条）后 `State.Hash()` 与双签保持字节级一致；
   - `PQ LeaseCertificate`、`PQ RecoveryStatement`、`PairApproval`、`MachineReplacementProof` 编码与双签往返测试；
   - `ExportOnly` 混合 HPKE `BuildGrantWithWrapKey` / `OpenGrantWithWrapKey` 确定性向量（含 `ContentSecret` 边界测试）；
   - `peerwire.NewCodec` 叠加 `psk` 前后的密文不互通性与往返测试，以及 PQ 缺 `psk`、经典带 `psk` 报错；
   - `recovery_code.go` `0b0000` 与 `0b0001` 编解码、HKDF 双派生测试；
   - `store_codec.go` 四种 `PersistedRecord` 组合（无尾段 / 仅尾段 1 / `u32(0)` + 尾段 2 / 尾段 1 + 尾段 2）往返测试。
2. **必测负向用例（确认移除对应校验代码时会失败）**：
   - **恢复码防降级**：持 `0b0001` PQ 恢复码面对中继返回 `NotFound` 或伪造的 `StateVersionV3` 链，必须硬拒绝，绝不回退 v3；旧码 `0b0000` 面对 PQ 链必须拒绝；保留位 `0b0010..0b1111` 必须拒绝解码。
   - **状态版本降级**：`4 -> 3` 转换被 `VerifyTransition` 与中继双重拒绝。
   - **中继替换 `Grant`**：中继用目标成员合法公钥重新封装随机 32 B 密钥替换其 `Grant`，成员解开后必因 `ContentCommit` 不匹配而 fail-closed。
   - **设备安装自检**：`Core.Member(selfID).MLKemPubHash` 与本地 ML-KEM 公钥不符时，安装状态立即 fail-closed。
   - **`pq-bind` 回放与篡改**：中继回放旧 `pq_bind_seq`、同序号改公钥、或替换 `xPub` 均被拒绝。
   - **配对 SAS 与 `e2e.Version` 负向**：篡改 `commit_I`、`trustBytes`、`r_I`、`r_J`、`pk_I`、`enc` 或任一设备长期公钥导致 SAS 不一致或 `Reveal` 验承诺失败；模拟中间人 `M` 在得知 `r_I, r_J` 后修改 `enc`（令两端 `enc` 不一致），验证 `SAS_I != SAS_J`；向 PQ 配对注入 `e2e.Version = 1` 信封被拒绝；8 位手输码场景下中间人替换 `pk_I'` 或 `enc'` 后无法在已知双方随机数时构造相同 SAS。
   - **不可逆操作双签缺失/篡改**：PQ 账户下 `DeleteAccount`、`DeleteMachineRecords`、`RegisterDevice`、`ApprovePairing`、`MachineReplacementProof` 缺少 `pq_signature` 或篡改任一字节均被拒绝。
   - **`VerifyTransition` 边缘**：`3 -> 4` 附带 `RecoveryStatement`、漏填 `PrevSecret`、未轮换 `RecoveryEd`、成员增删均被拒绝；`4 -> 4` 下 `existingRepair` 同时更换 `XPublic` 与 `MLKemPubHash` 被正确计为单次 `rotated=1` 并通过。
   - **旧中继协商**：模拟中继按旧中继的真实响应（未注册方法的 HTTP 404，映射为不带错误详情的 `NotFound`）应答且 `pq_state_supported=false`，验证设备停止重试、网络代次变化后重新探测，且升级卡准确展示「中继未升级」原因；带中继错误详情的 `NotFound` 不被当作不支持。
   - **本地存储损坏**：`PersistedRecord` 仅有 `u32(0)` 却无尾段 2、或尾段 2 带未知版本号时返回 `errStoreCorrupt`。

### 11.2 端到端与冻结快照回归策略

- **主要自动化回归（确定性、进常规测试）**：在 `testdata/` 冻结一套完整的经典 `v3` 账户快照（包含中继 SQLite 库、daemon `security-v4.db`、clientcore `PersistedRecord` 与已归档历史密文），由自动化测试直接以当前代码加载、原地升级表结构与记录、上报 `pq-bind`、执行 `3 -> 4` 升级、验证历史会话可读与新消息收发，以及执行一次 `v4` 新设备配对。
- **实时隔离端到端验收（交付前执行一次）**：在 `unset RA_SESSION RA_EXE REMOTE_AGENT_HOME` 与独立 `RA_DEV_DIR` 下用 `ios/scripts/dev-env.sh start --no-account` 完整走通：建经典账户（或从旧快照启动）-> 配对电脑（`v3`）-> 升级至 PQ 状态 -> 电脑与客户端继续收发消息且终端可用 -> 配对一台新设备（完整 PQ 配对流程），并记录覆盖与未覆盖项。

---

## 12. 全仓库依赖与修改清单

| 模块 / 层 | 涉及文件 | 改动摘要 |
|---|---|---|
| **Proto 与金样** | `proto/remoteagent/v1/{relay,remote,local}.proto`、`gen/**`、`ios/RemoteAgentCore/Sources/RAProto/**`、`web/src/gen/**`、`internal/relayproto/**` | 按第 3.7 节加 additive 字段与 `PutDevicePQKeys` RPC；更新指纹金样（`Relay-Impact: additive`） |
| **共享安全协议** | `shared/devicesec/{codec,state,hpke,lease,recovery,approval,envelope,proto,unpack}.go` | 拆 `Version` 常量；PQ Core (`ContentCommit`) / State / Lease / Recovery / Approval 编解码与双签；`BuildGrantWithWrapKey` / `OpenGrantWithWrapKey`；`VerifyTransition` `3->4` 分支与 `MLKemPubHash` 轮换；`DeflateBounded` |
| **点对点传输加密** | `shared/peerwire/codec.go` | `NewCodec(..., pq, psk)`，四处 `KDF` 调用在 PQ 下使用 `shared \|\| psk`；PQ 缺 `psk` 报错 |
| **配对加密信封** | `internal/e2e/{e2e,pair}.go` | 新增 `VersionPQ = 2`、`sealWithNonce` 对 v2 启用 `COMPRESSION_DEFLATE`、PQ 临时混合 KEM 与 Commit-Reveal SAS 辅助 |
| **中继服务端** | `internal/server/{server,services,security_state,security_lease,pairing,recovery,account_delete,enrollment,directory}.go` + SQLite 迁移 | 原地加列；接受 v3/PQ 状态并禁 `4->3`；按设备裁剪 `Grants`；`PutDevicePQKeys`（含 `pq_bind_seq` 单调性）；`ListDevices(include_pq_keys)` + `pq_state_supported`；`e2e.Version ∈ {1,2}`；`DeleteAccount` & `DeleteMachineRecords` 双签；PQ 配对转发 |
| **daemon** | `internal/deviceauth/{endpoint,pair,client}.go`、peerwire 调用点 | `storageVersion = 4` 原地加列 `mlkem_seed` / `pq_bind_seq`；自动生成并上报 `pq-bind`；`Unimplemented`（或不带错误详情的 `NotFound`）退避；安装 PQ 状态自检 `MLKemPubHash` 与 `ContentCommit`；支持 PQ 配对与 `peerwire` `psk` |
| **核心与依赖守卫** | `clientcore/pqverify/`（新）、`clientcore/corebind/crypto.go`、`clientcore/cmd/corewasm/**`、`clientcore/app/deps_test.go` | `circl/sign/mldsa/mldsa65` 网关、`hpke.ExportOnly()` 网关、5 处 `deps_test.go` 调整、`scripts/core/build.sh` WASM 预算更新 |
| **核心安全状态机与同步** | `clientcore/security/{recovery_code,store_codec,relay_rpc,workflow_notify,engine,pair,upgrade,recovery}.go`、`clientcore/sync/{types,directory,security_wire}.go` | 恢复码版本位与禁回退；`PersistedRecord` 尾段 2；启动「哈希链 + head 验签」；旧中继协商；升级状态机与互斥；`ListDevices` 按需取 PQ 公钥；`DeleteMachineRecords` 双签；`peerwire` `psk` 传入 |
| **Web 壳与 UI** | `web/src/core/security-executor.ts`、`web/src/core/{runtime,wasm-load}.ts`、设置页「账户安全」升级卡组件 | IndexedDB AES-GCM 封装 ML-KEM / ML-DSA 种子、`ExportOnly` 效果执行、升级卡 UI |
| **Android 壳与 UI** | `android/core/.../{SecurityExecutor.kt,CoreHostSecurity.kt}`、设置页「账户安全」升级卡 | Keystore 加密文件托管 ML-KEM / ML-DSA 种子、`ExportOnly` 效果执行、升级卡 UI |
| **iOS 壳与 UI** | `ios/RemoteAgentCore/Sources/RACore/SecurityExecutor.swift`、`ios/RemoteAgent/App/CoreHost+Security.swift`、设置页「账户安全」升级卡 | Keychain 托管 ML-KEM / ML-DSA 种子（iOS 17+）、`ExportOnly` 效果执行、升级卡 UI |
| **多语言文案** | `i18n/messages/*.json` + 生成产物 | 升级卡、未就绪设备、中继未升级、恢复码版本不匹配与安全停机提示文案（`python3 scripts/i18n.py generate && lint`） |
| **文档** | `docs/{scope,transport,architecture,plan,README}.md` | 写入 4 条威胁边界、更新 `transport.md:318`、补充网页私钥托管差异、`plan.md` 记录清理版后续项 |
