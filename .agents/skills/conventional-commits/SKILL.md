---
name: conventional-commits
description: 基于 Conventional Commits（约定式提交）v1.0.0 生成、重写、解释和严格校验 Git 提交消息，并从 staged diff 或工作区变更推导 type、scope、破坏性变更与 SemVer 影响。用于用户要求编写或修正 commit message、检查约定式提交合规性、判断提交对应的版本升级级别，或明确要求按 Conventional Commits 提交时；不要因普通 Git 查询或一般 SemVer 问题而触发。
---

# Conventional Commits

## 核心目标

把代码变更压缩为一条语义明确、机器可解析的 Conventional Commit v1.0.0 消息。默认只生成或校验消息；仅当用户明确要求执行提交时才运行 `git commit`。

需要逐条审计规范、处理多行 footer、解释 SemVer 或判断边界案例时，读取 [references/spec-v1.0.0.md](references/spec-v1.0.0.md)。

## 操作不变量

- 先区分“v1.0.0 规范要求”与“仓库团队策略”。项目可以收紧规范，但不得把项目策略冒充为核心规范。
- 不要擅自 `git add`、改写历史或提交。用户只要求消息时，保持工作树不变。
- 根据变更语义选择作为名词标签的 type，不要只按文件扩展名或关键词猜测。
- 让描述和正文匹配用户或仓库的自然语言；保留 `type`、footer token、`BREAKING CHANGE` 等机器标记的规范形式。
- 如果一个 diff 包含多个互不依赖的意图，建议拆成原子提交；不要用含糊标题掩盖混合变更。
- 不要把密钥、令牌、个人数据或无关 diff 内容复制进提交消息。

## 工作流

### 1. 确定任务模式

识别用户要执行的操作：

- **生成**：根据 diff、变更摘要、issue 或 PR 内容起草消息。
- **校验**：判断现有消息是否符合 v1.0.0，并给出最小修复。
- **重写**：保留原意与必要 footer，修复结构或提高准确性。
- **解释**：说明 type、breaking change 或 SemVer 影响。
- **提交**：只有用户明确要求实际提交时才执行 Git 写操作。

### 2. 收集仓库证据

从仓库根目录开始，按需读取 `AGENTS.md`、`CONTRIBUTING*`、commitlint 配置、`package.json` 中的相关配置，以及近期提交标题。项目规则优先决定允许的 scope、标题语言和额外风格。

根据用户指向的变更选择证据源：

1. 用户说“暂存变更”或准备提交时，优先查看 `git diff --cached --stat` 与 `git diff --cached`。
2. 暂存区为空时，明确说明这一事实；仅当用户指向工作区变更时再查看 unstaged diff 和 untracked 文件。
3. 用户已提供完整变更摘要时，不必为了形式重复扫描大型仓库。

不要仅凭 `git status` 推导提交语义；它只显示状态，不显示行为变化。

### 3. 判断原子意图

先回答“这一个提交对代码库造成的单一可观察变化是什么？”如果无法用一个因果完整的句子回答，指出建议拆分的边界，例如功能与无关重构、两个独立 bug 修复或生成物与源文件混杂。

### 4. 选择 type

按语义选择一个概括变更类别的名词标签，不使用封闭白名单。校验器只能检查 token 形状，type 是否真是符合变更语义的名词必须由这里审查：

| 变更语义 | type | v1.0.0 含义 |
| --- | --- | --- |
| 新增用户或调用者可用的功能 | `feat` | 必须使用；默认对应 MINOR |
| 修复错误行为 | `fix` | 必须使用；默认对应 PATCH |
| 只改文档 | `docs` | 常见扩展，无核心 SemVer 含义 |
| 不改变外部行为的结构调整 | `refactor` | 常见扩展 |
| 可测量的性能改进 | `perf` | 常见扩展 |
| 测试、构建、CI、格式或维护 | `test`、`build`、`ci`、`style`、`chore` | 常见扩展 |
| 其他项目定义的意图 | 自定义 type | v1.0.0 允许 |

先应用仓库自己的 type 策略。若语义同时像 `feat` 和 `fix`，根据对既有契约的影响判断：增加能力用 `feat`，恢复承诺行为用 `fix`。

### 5. 选择 scope 与 breaking 标记

- scope 可选；仅在它能稳定定位子系统、包、API 或组件时使用。
- 使用仓库已有 scope 词汇，不从单个文件名机械生成 scope。
- 若变更破坏兼容性，必须用 `!` 或 breaking footer 标记；任意 type 都可以是 breaking change。
- 前缀形式只能写成 `type!: description` 或 `type(scope)!: description`，`!` 必须紧邻冒号。
- footer 形式使用大写 `BREAKING CHANGE: description`，也接受同义 token `BREAKING-CHANGE: description`。
- 使用 `!` 时，让 description 直接概括破坏内容；复杂迁移说明放进 body 或 breaking footer。

### 6. 组装消息

使用完整结构：

```text
type(scope)!: concise description

optional body explaining motivation and consequences

Token: value
BREAKING CHANGE: migration or compatibility impact
```

遵守以下边界：

- header 必须包含作为名词标签的 type、英文半角冒号、一个空格和非空 description。
- body 出现时，与 header 之间留一个空行；用 body 解释动机、上下文与结果，不复述 diff。
- footer 出现时，与 body 留一个空行；没有 body 时，直接与 header 留一个空行。
- 普通多词 footer token 用连字符代替空格，如 `Reviewed-by`、`Signed-off-by`。
- issue 引用既可写 `Refs: #123`，也可写 `Refs #123`。
- 保留用户提供且仍然真实的 trailer，例如 `Co-authored-by`、`Refs` 或 `Signed-off-by`；不要捏造身份、issue 或签名。

### 7. 确定性校验

先把当前加载的 `SKILL.md` 所在目录解析为绝对路径并赋给 `skill_dir`。不要从用户目标仓库的 CWD 推导该路径，也不要执行目标仓库中碰巧同名的脚本。以下命令假定 `skill_dir` 已设置为实际技能目录。

生成或重写后运行：

```bash
python3 "${skill_dir}/scripts/conventional_commit.py" 'feat(parser): support tuple literals'
```

多行消息使用文件或标准输入：

```bash
python3 "${skill_dir}/scripts/conventional_commit.py" --file /path/to/commit-message.txt
python3 "${skill_dir}/scripts/conventional_commit.py" --json --file /path/to/commit-message.txt
```

当变更语义已知时增加语义约束：

```bash
python3 "${skill_dir}/scripts/conventional_commit.py" --expect-type fix 'fix(cache): avoid stale reads'
python3 "${skill_dir}/scripts/conventional_commit.py" --require-breaking 'feat(api)!: remove v1 endpoint'
```

校验器负责可判定的语法、breaking 标记和 SemVer 级别。它还会因 Git/C 字符串集成安全而拒绝 NUL，并阻止 type/scope 中的终端控制或 Unicode 行分隔符；把这类 `E_INPUT_*` 结果单独报告为输入安全限制，不要冒充 v1.0.0 核心错误。它无法仅从消息文本判断某个 diff 是否真的属于新功能或 bug 修复；必须结合第 2 步证据完成语义审查。

### 8. 输出结果

- **生成**：给出一个首选的、可直接使用的完整消息；说明 type/scope/breaking 与 SemVer 结论。只有存在真实语义歧义时才给少量备选。
- **校验**：先给 `valid` 或 `invalid`，再区分规范错误与项目风格偏差；为每个错误提供最小修复，不要重写用户未要求改变的语义。
- **重写**：保留真实 footer 和 breaking 信息，返回修正后的完整消息。
- **提交**：确认 staged diff 与候选消息一致，运行校验器，再执行用户明确授权的 `git commit`；不要顺带 stage 未授权文件。

## SemVer 结论

按最高优先级报告：

1. 任意 type 的 breaking change：`MAJOR`。
2. 否则 `feat`：`MINOR`。
3. 否则 `fix`：`PATCH`。
4. 其他 type：核心规范未定义隐式升级级别，交给项目策略或发布工具。

## 不要伪造规范

以下规则很常见，但不属于 Conventional Commits v1.0.0 的强制要求：type 白名单、type 必须小写、description 必须祈使语气、禁止句号、固定 50/72 字符限制、scope 枚举。只有仓库明确规定时才把它们作为项目策略执行。

`revert` 的发布语义也未由核心规范定义；按项目工具与策略处理。

## 维护校验器

仅在修改技能自身的解析器或规范摘要后运行回归测试；正常生成消息不必重复运行整套测试：

```bash
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -v -s "${skill_dir}/scripts" -p 'test_conventional_commit.py'
```
