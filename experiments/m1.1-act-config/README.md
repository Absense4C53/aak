# M1.1 ACT 配置加载与依赖追踪

本机基线为 Fedora 44 / WSL 2（x86_64）、GNU Make 4.4.1、AAK 66e93c3。ACT 安装于 `/opt/act`，使用 `generic` 技术配置。安装记录中的 actflow 修订为 `6c8c51594f4c7d203419e7c86bd9dfafa7f7f740`。

| 工具 | ELF Build ID |
| --- | --- |
| actsim | `485131d3baf4032717845efd4b6b6b3bb3e53150` |
| synth2 | `05475f33773e4ebd39c36d67087ca42bc96fc4a9` |

## 复现

在已配置 `ACT_HOME` 和 ACT 工具路径的 Fedora WSL 中，从 AAK 根目录运行以下命令。

```bash
bash experiments/m1.1-act-config/repro.sh tools
bash experiments/m1.1-act-config/repro.sh deps
```

`tools` 调用 `actsim` 和 `synth2 -F checkchp`。配置 A 的展开上限是 1，并声明 `flava`。配置 B 的上限是 8。`loop.act` 用 3 次和 12 次展开循环检验上限，`alpha.act` 和 `beta.act` 分别引用待测的 PRS flavor，`model.act` 用两个 CHP 子进程检验模型选择表。

`deps` 使用当前 AAK CLI 和 `aak.toml` 工程（M2.4 已移除旧 `aak.config.mk` 入口），在临时项目中给示例 DUT 加一个 3 次展开循环，测试仍只进行 3 笔事务。对照 `build/aak-toml/` 下 `source.d` 第一行、`checked.act` 的时间戳、`ring/current` 的链接目标和仿真通过标记。输出中的 `leaf-only-sim`、`entry-touched`、`restrictive-check` 和 `restrictive-decomp` 预期因限值 1 失败。以下“本机观测”保留 M1.1 时期的历史记录；`repro.sh` 的 `deps` 模式已迁移为 TOML CLI，失败状态按当前语义为准。

脚本会为每次运行创建并清理独立临时目录。工具调用限 5 秒，Make 调用限 20 秒，仿真限 4 秒，文件大小受 `ulimit -f 128` 限制。

## 本机观测

- 两款工具在 `-cnf=A -cnf=B` 时只读 B，交换顺序时只读 A。仅使用 `ACT_STD_CMDLINE` 时其中的 `-cnf` 生效，同时传显式 `-cnf` 时显式参数优先。
- 一个入口依次 include A、B 后，A 的 `flava` 与 B 的限值 8 同时生效。交换 include 顺序后限值变为 1。已测的同类型 `int`、`string` 标量以后定义为准。`string_table` 替换整表，`string_tablex` 保留原项并追加，`level.types.chp` 的告警变化也印证了这一点。
- 嵌套绝对 include 生效。相对路径从进程工作目录解析，仅在父配置目录或 `ACT_PATH` 下有匹配文件时失败。本机也观察到 `CAD_HOME/conf/generic` 回退、同一加载链中重复路径字面量被跳过，以及定义后 include 报错。
- `adepend -Vconfig` 只报告自定义入口，`source.d` 漏掉两级 include。只改叶文件时，检查和综合复用旧产物，CHP 仿真仍执行。将中间文件和叶文件列入 `CONFIG_DEPS` 后，修改叶文件会更新 `source.d` 并重跑检查和 ring 综合。
- 限值为 1 时，触碰入口后 `check` 确实因上限失败。实际 ring、decomp→ring 和 CHP 仿真仍通过，对应综合和仿真配方追加了各自的 `-cnf`。PRS 仿真配方共享此参数排列，M1.1 未运行 PRS 仿真。

上游源码显示 `Act::Init` 先处理环境参数，再处理显式参数，最终读取一个自定义入口。表类型行为和依赖遗漏以上述本机证据为准。 [上游 Act::Init](https://github.com/asyncvlsi/act/blob/master/act/act.cc#L348-L434)

后续回归测试优先锁定两点。每阶段用单入口保留项目配置及阶段配置，修改间接包含的配置文件应触发必要重建。
