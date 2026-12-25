# vHCU 客户自测与驱动兼容复测

本工具验证 **vHCU** 的三条实际调用路径：`hy-smi` 命令、直接 C DMI/RSMI 接口、当前源码的 Go 公开 API。一次运行即可列出成功、失败、未覆盖项，并保留错误码和原始日志。

这是 DCGM 客户自测的 vHCU 部分；HTTP 服务、dcgmi 及其他监控/诊断功能不在本工具覆盖范围内。项目通用 HTTP/CLI 检查入口为根目录的 `test_get_apis.sh`，可分别运行，不能用本工具的通过代替全项目验收。

## 1. 环境准备

- Linux；完整项目源码，保留 `go.mod`、`go.sum`、`pkg/dcgm/` 和本工具目录。
- 所有模式需要 Go 编译标准库调度器，版本遵循项目 `go.mod`（当前 Go 1.22，工具链声明为 1.22.8）。
- 只测 HY 需要 hy-smi 和相应驱动环境，不编译 C/Go 探针。只测 C 需要 C11 编译器（如 GCC）、项目头文件及 DMI/RSMI 库，不运行 HY 或 Go 探针。
- 测 Go 需要 C 编译器、项目 Go 依赖和驱动库，因为项目 API 使用 CGO；首次构建需要已缓存或能下载 Go 依赖。目标驱动须已加载、设备节点可访问。
- 默认库目录 `/opt/hyhal/lib`；C 探针需要 `libhydmi.so`、`librocm_smi64.so`。当前 Go 包还会链接 MIG 等驱动库，具体缺库信息见构建日志。使用同一套匹配的驱动/用户态库。
- 用户需有设备访问权限；权限不足时用有权限的用户运行。不要只因某次查询失败就直接修改设备。
- 不需要 Python、pip 或 jq。此版本现场编译探针，需要 Go/C 工具链；不是脱离源码即可使用的单文件脚本。

进入项目根目录后先检查：

```sh
go version
cc --version
command -v hy-smi
ls -l /opt/hyhal/lib/libhydmi.so /opt/hyhal/lib/librocm_smi64.so
sh samples/tests/vhcu/verify.sh --help
```

若 hy-smi 不在 PATH，后面的运行命令增加 `--hy-smi /实际路径/hy-smi`。可用 `--cc /路径/cc`、`--go /路径/go` 指定编译器；`--cc` 选择独立 C 探针的编译器，Go 的 CGO 编译器仍遵循 Go 的 `CC` 环境变量。构建缓存遵循 `GOCACHE`，未设置时自动使用按用户区分的临时缓存目录。

## 2. 第一次测试：默认只读

在项目根目录执行：

```sh
sh samples/tests/vhcu/verify.sh
```

默认检查全部已发现的物理卡和 vHCU；不创建、更新、销毁或启停设备，不切换加密状态。无需先启动 HTTP 服务。

也可按下面 7 种组合选择测试范围。指定一个参数就只测这一层；指定两个或三个会自动按命令/接口的对应关系比较返回字段。不指定时等同全三层。

| 范围 | 执行命令 |
|---|---|
| 只测 HY | `sh samples/tests/vhcu/verify.sh --test-hy` |
| 只测底层 C | `sh samples/tests/vhcu/verify.sh --test-c` |
| 只测 Go API | `sh samples/tests/vhcu/verify.sh --test-go` |
| HY 与 C | `sh samples/tests/vhcu/verify.sh --test-hy --test-c` |
| HY 与 Go | `sh samples/tests/vhcu/verify.sh --test-hy --test-go` |
| C 与 Go | `sh samples/tests/vhcu/verify.sh --test-c --test-go` |
| HY、C、Go | `sh samples/tests/vhcu/verify.sh --test-hy --test-c --test-go` |

未选层不执行、不构建探针，也不计入本轮失败数。Go-only 仍会经 CGO 调用底层库，分层参数区分的是测试入口。

等脚本结束即可，它会自动显示中文结果、需要排查的设备、退出码和报告路径，无需另行输入 `rc=$?` 或 `printf`。退出码是给自动化流程判断结果的数字，含义见下表。

仅对指定物理卡做物理资源检查：

```sh
sh samples/tests/vhcu/verify.sh --device 0
```

`--device` 限制物理资源查询范围；全局设备数量、加密状态、vHCU 列表和部分组合查询仍会采集。它不是“只接触该卡”的隔离选项。

每次默认生成一个新目录并打印位置：

```text
test-results/vhcu/<时间戳-唯一后缀>/
  summary.txt   中文结论、错误概括、执行表/比较表和退出码
  report.md     两张表、全部执行记录、失败接口、原始状态码和日志位置
  report.json   所选层、两方/三方比较计数、调用 ID、失败编号和环境证据
  raw/          查询、编译、依赖及环境采集的 stdout/stderr
  bin/          本轮编译的 C / Go 探针
  journal.json  仅写入模式生成
```

也可指定新目录：

```sh
sh samples/tests/vhcu/verify.sh --output ./test-results/vhcu/my-first-run
```

已有目录会被拒绝，避免覆盖旧记录。整个 `test-results/` 已被 Git 忽略；报告中的日志路径指向测试机器的输出目录，回传时保留目录结构。

采集脚本请同步更新默认目录和 `report.json` 的筛选条件：新报告的顶层 `scope` 为 `"vhcu"`，`schema_version` 仍为 `1`。`--output` 只改变保存位置。历史报告保留原路径和原标识。

## 3. 怎么判断结果

终端按“中文结论 → 错误概括 → 测试执行表 → 结果比较表 → 退出码和日志路径”显示，与 `summary.txt` 一致。编译、初始化和关闭记录单列，不与业务接口混计。同一设备的 C/Go 同类错误共享错误编号（如 E001），报告仍逐条保留实际失败记录。

虚拟卡利用率查询要区分两种情况：

| 情况 | 测试执行表 | 对结果的影响 |
|---|---|---|
| 探针正常返回接口错误（如 C 状态码 12） | 正常；利用率 0（查询失败，使用默认值） | 不计为失败。默认 0 不参与比对，也不代表实际利用率为 0。 |
| 调用超时或探针异常退出，未返回有效结果 | 失败 | 计入失败次数，不使用默认值。 |

例如，虚拟卡 0 的 C、Go 利用率查询均**超时**，终端将两次失败合并为一条提示（E001），执行表仍记录两次失败。下面仅展示部分输出：

```text
测试完成：发现异常（只读模式）
测试范围：HY 命令 + C 接口 + Go 接口
需要排查：
  1. [E001] 虚拟卡 0：利用率查询失败（C、Go）
...
退出码：1（发现异常）
详细报告：<本轮输出目录>/report.md
```

测试执行表回答“具体测了哪个命令/接口，执行是否正常”：

| 检查项 | 设备 | 层 | 实际命令或接口 | 结果 | 说明 |
|---|---|---|---|---|---|
| 物理卡资源 | 物理卡 0 | HY | `hy-smi virtual --device 0 --show-device-info` | 正常 | 资源查询成功 |
| 虚拟卡利用率 | 虚拟卡 0 | C | `dmiGetVDevBusyPercent(0)` | 失败 | 调用超时；E001 |
| 虚拟卡利用率 | 虚拟卡 0 | Go | `VDevBusyPercent(0)` | 失败 | 调用超时；E001 |

C 调用展示接口名和输入参数，省略输出指针；不是可直接编译的完整 C 语句。完整参数、原始命令输出、C 状态码和 Go error 保存在日志中。

结果比较表回答“对应查询的哪些字段相同，哪些有差异”：

| 检查项/字段 | 设备 | HY | C | Go | 比较结论 |
|---|---|---|---|---|---|
| 计算单元数 | 虚拟卡 0 | 60 | 60 | 60 | 三方一致 |
| 利用率 | 虚拟卡 0 | 不提供 | 查询失败 | 查询失败 | 无法比较 |

两层测试只显示所选两层；单层显示“未启用跨层比较”，不会因没有三方比较而报失败。HY 没有利用率命令时明确显示“不提供”，不会补零。选中且应提供字段的层调用失败或字段缺失时显示“无法比较”，不能把另外两层相同判成三方一致。

需要在终端逐项查看状态、接口和日志位置时执行：

```sh
sh samples/tests/vhcu/verify.sh --verbose
```

以下状态用于详细报告与 `--verbose` 输出：

| 状态 | 含义 | 处理方式 |
|---|---|---|
| PASS | 调用按规则通过、结构自检通过或所选参与方比对一致 | 单层自检不计为跨层比较；虚拟卡利用率使用默认值时，调用仍记为 PASS，但不计入比对一致数 |
| FAIL | 调用失败、字段不一致、写入目标未生效或恢复失败 | 按接口名、ID、错误码和日志排查 |
| WARN | 动态差异或 Go 回退语义等 | 阅读原因；不能当作所有条件都通过 |
| SKIP | 因初始化失败、无 vHCU 等条件未执行 | 补齐条件再测；不算通过 |
| N/A | 无对应项、字段不提供或缺少必要结果 | 结合中文结论区分“无对应项”和“无法比较”，不补零 |

| 总结果 / 退出码 | 含义 |
|---|---|
| PASS / 0 | 本次执行项通过 |
| PARTIAL / 0 | 已完成所选层的可执行检查，仍有 WARN/SKIP/N/A，需阅读覆盖情况 |
| FAIL / 1 | 存在接口、比对或恢复失败 |
| INCOMPLETE / 2 | 无业务检查完成或必要枚举不完整；如 C 知道有 vHCU 但未找到完整有效 ID，或 HY 空白列表无法确认零设备 |
| 构建失败 / 2 | 探针构建失败；即使报告还有查询结果，也不能作为完整验收 |
| 启动、参数或输出目录错误 / 2 | 如 Go 编译器缺失或入口构建失败；终端直接说明原因，可能没有报告 |
| 中断 / 130 | 收到 Ctrl+C/TERM；写入模式先尝试恢复，再退出，需核对报告及 journal |

不要只用退出码 0 宣称“全部兼容”：必须同时看所选层、两方/三方字段比对数及 SKIP/N/A。两个或三个路径都报错仍是 FAIL。无既有 vHCU 时，默认只读不能验证单 vHCU 的查询或写入能力。

C 头文件没有完整枚举 vHCU ID 的接口，C-only 会读取 `/etc/vdev/vdev*.conf` 作为候选，再逐个用 C 查询并核对有效 ID 数量；不假设 ID 连续。候选缺失导致覆盖不完整会明确报告，不会暗中运行 HY/Go 补齐。

CU、总显存、所属卡、数量等静态字段严格比对；查询显存统一为 bytes，创建/更新参数为 MiB。已用显存/利用率不是同时采样，动态差异默认 WARN；`--dynamic-tolerance N` 可设置严格绝对容差（显存单位 bytes，利用率单位百分点，统一使用同一个 N）。

## 4. 覆盖的命令和接口

vHCU 管理使用 DMI；RSMI 补充物理设备枚举与 BDF。

按不同业务函数名统计，只读模式 C 覆盖 9 个 DMI 查询和 2 个 RSMI 查询；Go 覆盖 15 个只读 API。写入模式通过 HY 和 Go 测创建、更新和销毁；`--all` 增加批删和 Go 配对启停，全局加密需另开启 `--encryption-test`。Go 本身通过 CGO 调用底层库。`dmi_virtual.h` 共 17 个活动声明，其中 `dmiInitDevice` 未测、无现有 Go 封装；`dcgm.Init()` 不等于它。实际执行数量依设备和模式而变，按卡重复调用及字段比较数都不是接口总数。

| 检查项 | HY 命令/动作 | C 接口 | Go 公开 API |
|---|---|---|---|
| 物理数量/资源 | `--show-device-info` | `dmiGetDeviceCount` / `dmiGetDeviceInfo` | `DeviceCount` / `GetDeviceInfo` |
| 剩余资源 | `--show-remaining-info` | `dmiGetDeviceRemainingInfo` | `DeviceRemainingInfo` |
| 虚拟数量/列表/详情 | `--show-vdevice-info` | `dmiGetVDeviceCount` / `dmiGetVDeviceInfo` | `VDeviceCount` / `VDeviceInfos` / `VDeviceSingleInfo` |
| 虚拟利用率 | 文本有此字段才比对 | `dmiGetVDevBusyPercent` | `VDevBusyPercent` |
| 物理利用率 | 文本有此字段才比对 | `dmiGetDevBusyPercent` | `HCUUse` |
| 加密状态 | `--show-encrypted-status` | `dmiGetEncryptionVMStatus` | `EncryptionVMStatus` |
| BDF/物理枚举 | 主命令 `--showbus` / 无独立枚举对等项 | `rsmi_dev_pci_id_get` / `rsmi_num_monitor_devices` | `PicBusInfo` / `NumMonitorDevices` |
| 组合信息 | 对照前述查询 | 单独资源查询作为参照 | `VDeviceByDvInd` / `GetDeviceByDvInd` / `AllDeviceInfos` / `DeviceInfos` |
| 创建 | `--create-vdevices` | `dmiCreateVDevices` | `CreateVDevices` |
| 更新 | `--update-vdevice` | `dmiUpdateSingleVDevice` | `UpdateSingleVDevice` |
| 单设备/物理卡批删 | `--destroy-vdevices` | `dmiDestroySingleVDevice` / `dmiDestroyVDevices` | `DestroySingleVDevice` / `DestroyVDevice` |
| 配对启停 | 无对应命令 | `dmiStartVDevice` / `dmiStopVDevice` | `StartVDevice` / `StopVDevice` |
| 加密切换 | `--enable-encrypted` / `--disable-encrypted` | `dmiSetEncryptionVMStatus` | `SetEncryptionVMStatus` |

创建、更新和删除仅显式写入模式执行；启停须加 `--all`，加密切换还需单独开关。

## 5. 完整写入测试

只在**已指定、空闲、没有既有 vHCU、由本轮独占管理**的测试卡运行。先停用该卡的外部调度与自动分配，确认不会有其他管理员/程序同时创建或操作 vHCU。本工具锁只约束同一工具，不能锁住外部管理器。

基础写入模式使用 HY 和 Go 分别进行创建、更新和单个销毁，并通过这两层进行必要的读回和归属核验。写入模式不接受 `--test-hy`、`--test-c`、`--test-go` 选层参数。Shell 入口仍需先编译标准库调度器以解析参数。

先只读检查目标卡和全局列表，再明确设置测试卡 ID（以下 1 只是示例，不表示本机卡 1 已获准使用）：

```sh
TEST_DEVICE=1
sh samples/tests/vhcu/verify.sh --device "$TEST_DEVICE"

# 确认报告与独占条件后，再执行以下写入命令。
sh samples/tests/vhcu/verify.sh \
  --write-test --device "$TEST_DEVICE" \
  --cus 8 --memory-mib 1024
```

工具拒绝目标卡上已有 vHCU、忙碌状态未知/非零、资源不足或核验快照不完整的情况。默认创建 8 CU/1024 MiB，随后保持 CU 不变、更新为 2048 MiB，需预留更新后的资源。

需要完整检查时，显式加 `--all`：

```sh
sh samples/tests/vhcu/verify.sh --write-test --all --device "$TEST_DEVICE" \
  --cus 8 --memory-mib 1024
```

完整模式先做三层只读检查，再通过 HY、Go 测创建、更新、单删及单独一轮批删，并测试 Go 配对启停；C 参与只读核验。基础模式不运行完整只读测试、启停或批删。每次回读核对参与层一致及实际达到请求值，并确认恢复基线。

此前实机曾出现销毁后长驻 Go 进程数量仍为旧值，导致恢复核验失败；此情况仍按异常停止，不能将完整写入测试视为已通过实机验证。

只登记并清理本轮能唯一证明归属的设备。创建失败/歧义、更新超时、ID 或配置被外部替换时，停止后续写入，并在 `journal.json` 留恢复线索。此时不要直接执行全卡删除；交由管理员核对现场状态。Ctrl+C/TERM 时先回收写入子进程，再恢复；SIGKILL、断电和内核异常不保证自动清理。

自定义更新参数示例：

```sh
sh samples/tests/vhcu/verify.sh \
  --write-test --device "$TEST_DEVICE" \
  --cus 8 --memory-mib 1024 --update-cus 16 --update-memory-mib -1
```

`-1` 表示该更新字段不变，对应 HY 命令的 `*`。至少一项资源必须真的变化。

全局加密切换影响全部设备，另需明确开启：

```sh
sh samples/tests/vhcu/verify.sh \
  --write-test --all --device "$TEST_DEVICE" \
  --cus 8 --memory-mib 1024 --encryption-test
```

它使用全局锁，保存原状态、实际切换到相反状态，再恢复并核验；恢复失败计入总失败。

## 6. 新驱动升级前后怎么复测

保持同一版本的 DCGM 源码、同一组参数和设备范围；记录 vHCU 配置及业务占用变化。先保存旧驱动报告，再由管理员按驱动安装流程升级驱动与匹配的用户态库、完成要求的重启/加载，之后重跑。

```sh
# 升级前：目录名称自行标明实际驱动版本，且每次必须是新目录。
sh samples/tests/vhcu/verify.sh --output ./test-results/vhcu/driver-old-readonly

# 驱动升级、用户态库同步和设备就绪后：
sh samples/tests/vhcu/verify.sh --output ./test-results/vhcu/driver-new-readonly
```

分别查看两个 `summary.txt` / `report.md`：关注新增 FAIL、从 PASS 变为 SKIP/N/A、静态值变化和覆盖减少。`report.json` 保存实际参数、内核、可读的驱动模块/DTK 版本、源码 Git 版本/修改状态、关键源码与实际加载库的 SHA-256、依赖日志。缺失的版本项会明确记录不可获取，不猜版本；输出里的源码修改记录不包含 diff 内容或凭证。

这里是两次独立验证，没有自动跨报告豁免或基线差异判定；原有 FAIL 仍会继续报告。动态显存/利用率变化需结合负载解释。HY 可能内嵌不同库实现，三方相同不代表物理测量绝对准确。

完整兼容验收还应在指定测试卡上对两个驱动分别运行同样的显式写入测试。没有执行写入时，只能给出只读范围的结论。

## 7. 报错后的快速排查

虚拟卡利用率的判定规则和超时示例见[第 3 节](#3-怎么判断结果)。如果执行表提示“查询失败，使用默认值”，即使退出码为 0，也应按调用 ID 在 `report.json` 中查看 `fallback_error` 和 C 状态码（如有），并核对 `raw/` 中的原始输出。

| 现象 | 先查什么 |
|---|---|
| 编译失败 | `raw/build-c.stderr.txt` / `raw/build-go.stderr.txt`，确认编译器、头文件、Go 依赖和库是否齐全 |
| Go Init 超时或失败 | `raw/go-init.stdout.txt`、`raw/go-worker.stderr.txt`、设备节点与驱动加载状态；后续 Go SKIP 不算已执行 |
| DMI code=13 | `DMI_STATUS_ERROR_NOT_INITIALIZED`；查目标驱动/用户态运行时是否就绪 |
| DMI code=12 | `DMI_STATUS_QUERY_VDEV_INFO_FAILED`；核对摘要中的接口、vHCU ID、配置/设备现场及当前库版本；仅凭该码不能确定根因 |
| 两层相同、某层字段缺失 | 查看 N/A；不能补 0 或当成三方通过 |
| 静态字段不一致 | 看报告中的三方值、ID、单位以及实际加载的库；先区分封装、CLI 版本和底层差异 |
| 写入/恢复不确定 | 保存 `journal.json`，停止继续写入，核对本轮登记的设备和当前现场 |

Go 利用率有配置不可读时返回 `0,nil`、`cu_count=0` 时回退物理利用率的分支，报告会标记语义；不能把这些值直接理解为完成了实际 vHCU 采样。

向维护者反馈时提供：执行的完整命令、退出码、驱动/DTK/DCGM 版本、测试设备范围、完整输出目录和复现条件。可打包报告与日志，通常无需回传 `bin/`：

```sh
# 替换 RUN_DIR 为本轮实际输出路径；只读运行没有 journal.json。
RUN_DIR=./test-results/vhcu/driver-new-readonly
tar -czf vhcu-report.tar.gz -C "$RUN_DIR" summary.txt report.md report.json raw
```

写入测试反馈另附 `journal.json`；不需要提供 SSH 凭证、API key 或完整环境变量。

## 8. 开发者回归与 Git 交付

```sh
# 在项目根目录执行；离线测试不会操作 HCU。
go test ./samples/tests/vhcu/runner -count=1
go test -race ./samples/tests/vhcu/runner -count=1
sh -n samples/tests/vhcu/verify.sh
```

Go 离线状态替身验证解析、三方比较、所有权、生命周期、恢复及中断，不能代替实机写入验收。客户入口现场编译并调用当前项目公开 API，不依赖已部署的 HTTP 服务。

正式工具源码、离线测试和本文都位于 `samples/tests/vhcu/`。旧入口已移除，请从项目根目录运行 `sh samples/tests/vhcu/verify.sh`，并同步更新自动化脚本中的调用路径。发布无需携带被忽略的 `scripts/`、`hcuinfo/`、Python 参考版、本机报告或测试二进制。

后续提交只审阅本工具、测试文档/导航和 `test-results/` 忽略规则；与本轮无关的业务源码修改单独处理。GitHub 提交和推送仍按项目发布流程执行。
