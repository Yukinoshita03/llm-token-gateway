# Conventional Commits Skill

> 默认文档语言：简体中文。

一个面向 Codex 的可复用 skill，用于根据代码变更生成、重写、解释和校验符合 [Conventional Commits（约定式提交）v1.0.0](https://www.conventionalcommits.org/zh-hans/v1.0.0/) 的 Git 提交消息。

它把工作分成两层：Codex 结合 diff 和仓库上下文判断变更语义；随附的 Python 校验器负责检查可确定的消息结构、breaking 标记和 SemVer 结果。

## 功能

- 根据 staged diff、工作区变更摘要、issue 或 PR 上下文生成提交消息。
- 从变更语义判断 `type`、可选 `scope`、破坏性变更和 SemVer 影响。
- 校验已有 Conventional Commit 消息，或在保留原意的前提下做最小修正。
- 支持 body、多个 footer、多行 footer value、`!`、`BREAKING CHANGE` 和 `BREAKING-CHANGE`。
- 接受规范允许的自定义 type，不把常见 type 列表误当成封闭白名单。
- 提供纯标准库 Python CLI，支持位置参数、文件、标准输入、JSON 输出和语义约束。
- 仅在用户明确要求实际提交时执行 `git commit`；生成或校验消息不会擅自暂存文件、改写历史或提交。

本项目是 Codex skill，不会自动安装 Git `commit-msg` hook，也不是 commitlint 插件。校验脚本只判断消息文本中可机器判定的部分；`feat`、`fix` 或 breaking change 是否符合真实变更，仍需结合 diff 审查。

## 安装

根据 [OpenAI Docs：Build skills](https://learn.chatgpt.com/docs/build-skills)，用户级 skill 的 canonical 目录是 `$HOME/.agents/skills`，并支持软链接。已有 Codex 环境如果使用 `$CODEX_HOME/skills`（默认通常对应 `~/.codex/skills`），也可以把下面的安装根目录替换为该兼容路径。

### 方式一：直接克隆到 skills 目录

```bash
USER_SKILLS_DIR="$HOME/.agents/skills"
mkdir -p "$USER_SKILLS_DIR"
git clone https://github.com/Enactivism/conventional-commits.git \
  "$USER_SKILLS_DIR/conventional-commits"
```

### 方式二：克隆后创建软链接

适合需要在独立工作区维护源码的情况：

```bash
git clone https://github.com/Enactivism/conventional-commits.git \
  /absolute/path/to/conventional-commits

USER_SKILLS_DIR="$HOME/.agents/skills"
mkdir -p "$USER_SKILLS_DIR"
ln -s /absolute/path/to/conventional-commits \
  "$USER_SKILLS_DIR/conventional-commits"
```

如果 GitHub 仓库为私有仓库，请先配置访问凭据，或把 HTTPS 地址换成 `git@github.com:Enactivism/conventional-commits.git`。

目标目录或软链接名称建议保持为 `conventional-commits`。Codex 通常会自动检测新增 skill；如果没有出现，请重启 Codex 后再验证。

## 在 Codex 中使用

显式调用 `$conventional-commits`：

```text
使用 $conventional-commits 根据当前暂存区生成并校验一条提交消息。
```

更多示例：

```text
使用 $conventional-commits 校验这条消息，并只做必要修正：
feat(api): add batch lookup
```

```text
使用 $conventional-commits 根据当前 diff 判断是否存在破坏性变更，并给出 SemVer 影响。
```

```text
使用 $conventional-commits 重写下面的提交消息，保留真实的 footer：
...
```

如果希望 Codex 实际提交，请明确授权并说明提交范围：

```text
使用 $conventional-commits 校验当前 staged diff，然后提交这些暂存变更。
```

skill 的默认行为是生成、解释或校验消息。它不会因为普通 Git 查询或一般 SemVer 问题自动执行提交。

## 消息结构

```text
type(scope)!: concise description

optional body explaining motivation and consequences

Token: value
BREAKING CHANGE: migration or compatibility impact
```

其中 `scope`、`!`、body 和 footer 都是可选部分。SemVer 推导规则如下：

| 条件 | SemVer 影响 |
| --- | --- |
| 任意 type 带 breaking 标记 | `MAJOR` |
| 非 breaking 的 `feat` | `MINOR` |
| 非 breaking 的 `fix` | `PATCH` |
| 其他 type | 核心规范未定义，由项目策略或发布工具决定 |

## 独立使用校验器

校验器只依赖 Python 标准库。请在仓库根目录执行以下命令。

### 校验单行消息

```bash
python3 scripts/conventional_commit.py \
  'feat(parser): support tuple literals'
```

### 从文件或标准输入读取多行消息

```bash
python3 scripts/conventional_commit.py --file /path/to/commit-message.txt
```

```bash
printf '%s\n' 'fix(cache): avoid stale reads' | \
  python3 scripts/conventional_commit.py
```

`--file -` 也表示从标准输入读取：

```bash
python3 scripts/conventional_commit.py --file -
```

位置参数 `MESSAGE` 与 `--file` 不能同时使用。所有输入按 UTF-8 处理。

### 获取 JSON 结果

```bash
python3 scripts/conventional_commit.py --json \
  'feat(api)!: remove the v1 endpoint'
```

JSON 包含 `valid`、诊断信息、解析结果和可推导的 `semver`。

### 加入已知的语义约束

当你已从 diff 确认变更类型时，可以要求消息必须匹配该 type：

```bash
python3 scripts/conventional_commit.py \
  --expect-type fix \
  'fix(cache): avoid stale reads'
```

当你已确认变更不向后兼容时，可以强制要求 breaking 标记：

```bash
python3 scripts/conventional_commit.py \
  --require-breaking \
  'feat(api)!: remove the v1 endpoint'
```

### 退出码

| 退出码 | 含义 |
| --- | --- |
| `0` | 消息通过校验 |
| `1` | 消息无效，或不满足指定的语义约束 |
| `2` | 命令行用法、文件读取或 UTF-8 输入错误 |

CLI 还会拒绝 NUL，并限制 type/scope 中可伪造终端输出的控制字符。这些属于工具集成安全策略，不是 Conventional Commits v1.0.0 的核心规范要求。

## 目录结构

```text
.
├── README.md                             # 默认中文说明
├── SKILL.md                              # Codex skill 的触发条件与执行工作流
├── agents/
│   └── openai.yaml                       # skill 的显示信息与默认提示
├── references/
│   └── spec-v1.0.0.md                    # 面向 agent 的 v1.0.0 规范归纳
└── scripts/
    ├── conventional_commit.py            # 确定性解析与校验 CLI
    └── test_conventional_commit.py       # 回归测试
```

## 开发与测试

修改解析器、规范摘要或相关行为后，运行完整测试：

```bash
PYTHONDONTWRITEBYTECODE=1 \
python3 -m unittest discover -v \
  -s scripts \
  -p 'test_conventional_commit.py'
```

也可以用 CLI 做快速检查：

```bash
python3 scripts/conventional_commit.py --json \
  'fix(net): avoid stale routes'
```

贡献时请保持下面的边界：

1. 分开报告“核心规范错误”和“项目自定义风格”。
2. 不要把 type 白名单、小写 type、祈使语气、禁止句号、固定标题长度或 scope 枚举实现成 v1.0.0 的通用强制规则。
3. 不要仅凭消息文本推断真实变更语义；语义判断必须结合 diff 或用户提供的上下文。
4. 新增解析行为时同步补充回归测试，并覆盖合法与非法边界。
5. 不要在生成提交消息时捏造身份、issue、签名或其他 footer。

## 规范边界与来源

本项目依据以下资料整理：

- [约定式提交 1.0.0（简体中文）](https://www.conventionalcommits.org/zh-hans/v1.0.0/)
- [Conventional Commits 1.0.0（English）](https://www.conventionalcommits.org/en/v1.0.0/)

[references/spec-v1.0.0.md](references/spec-v1.0.0.md) 是为了 agent 执行和边界判断而编写的归纳，不是官方规范全文的副本。严格合规结论应以官方 v1.0.0 页面为准。官方规范页面标注为 [CC BY 3.0](https://creativecommons.org/licenses/by/3.0/)；这不等同于为本仓库代码声明许可证。

项目可以通过 commitlint、发布工具或贡献指南增加更严格的规则，但这些规则应清楚标记为项目策略。核心规范本身没有规定 `revert` 的 SemVer 行为，也没有规定所有提交都必须包含 scope、body 或 issue footer。
