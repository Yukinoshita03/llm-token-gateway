# Conventional Commits v1.0.0 操作参考

## 目录

- [来源与范围](#来源与范围)
- [完整结构](#完整结构)
- [规范性要求](#规范性要求)
- [类型与 SemVer](#类型与-semver)
- [Breaking change](#breaking-change)
- [Footer](#footer)
- [合法示例](#合法示例)
- [核心规范没有要求什么](#核心规范没有要求什么)
- [解析边界](#解析边界)

## 来源与范围

- 权威来源：[约定式提交 1.0.0（简体中文）](https://www.conventionalcommits.org/zh-hans/v1.0.0/)
- 消歧来源：[Conventional Commits 1.0.0（English）](https://www.conventionalcommits.org/en/v1.0.0/)
- 原规范页面标注为 [CC BY 3.0](https://creativecommons.org/licenses/by/3.0/)；本文是面向 agent 执行的归纳，不是规范全文副本。

严格合规结论以官方 v1.0.0 为准。仓库的 commitlint、Angular 风格或发布工具可以增加约束，但这些扩展应单独标为“项目策略”。

## 完整结构

```text
header  = type [ "(" scope ")" ] [ "!" ] ": " description
message = header [ blank-line ( body [ blank-line footer-block ] | footer-block ) ]
```

```text
type(scope)!: description

optional body

Token: value
Token #value
```

概要语法常写作：

```text
<type>[optional scope]: <description>

[optional body]

[optional footer(s)]
```

规范第 1、11、13 条进一步定义了可选的 `!`；完整实现不能漏掉它。

## 规范性要求

以下 16 项按官方编号归纳；“必须/禁止/可以”沿用 RFC 2119 强度。

1. 每条消息必须以由名词构成的 type 开头，之后依次可有 scope 和 `!`，然后必须是英文半角 `: `。
2. 为应用或库实现新功能时，type 必须是 `feat`。
3. 修复应用 bug 时，type 必须是 `fix`。
4. scope 可以省略；出现时必须是描述代码库某部分的名词，并置于圆括号中。
5. 非空 description 必须直接跟在前缀的冒号与空格后。
6. 可以写较长 body；出现时必须在 description 后隔一个空行开始。
7. body 内容自由，可以用换行或空行分段。
8. 可以写一个或多个 footer；每项由 token、分隔符和 value 构成。分隔符只能是 `: ` 或 ` #`。
9. 普通 footer token 中的空白必须改成 `-`，如 `Acked-by`；`BREAKING CHANGE` 是保留空格的例外。
10. footer value 可以包含空格和换行；直到下一个合法 token/分隔符组合才开始下一项 footer。
11. 破坏性变更必须在 header 或 footer 中标记。
12. footer 形式必须使用大写 `BREAKING CHANGE: `，后跟非空说明。
13. header 形式必须把 `!` 直接放在 `:` 前。使用 `!` 后可以省略 breaking footer，但 description 必须描述破坏内容。
14. 可以使用 `feat`、`fix` 之外的自定义 type。
15. 工具解析普通结构单元时不得区分大小写；`BREAKING CHANGE` 是例外并且必须大写。
16. `BREAKING-CHANGE` footer token 必须被视为 `BREAKING CHANGE` 的同义形式。

## 类型与 SemVer

| 条件 | 核心语义 | 默认 SemVer 影响 |
| --- | --- | --- |
| `feat` | 新功能 | MINOR |
| `fix` | bug 修复 | PATCH |
| 任意 type + breaking 标记 | 不兼容变化 | MAJOR |
| 其他 type | 项目自定义意图 | 未定义 |

Breaking 优先级最高。`docs`、`refactor`、`perf`、`test`、`build`、`ci`、`style`、`chore` 是常见扩展，不是核心规范的封闭白名单。

## Breaking change

前缀形式：

```text
feat!: remove legacy protocol
feat(api)!: remove the v1 endpoint
```

footer 形式：

```text
feat: replace the configuration format

BREAKING CHANGE: version 1 configuration is no longer accepted
```

同义 footer：

```text
BREAKING-CHANGE: version 1 configuration is no longer accepted
```

两种标记可以同时出现。Breaking change 不限于 `feat` 或 `fix`。严格模式下，让 `BREAKING CHANGE` 和同义的 `BREAKING-CHANGE` 都保持大写；`Breaking Change:`、`breaking-change:` 不作为合规 breaking marker。

## Footer

合法起始行：

```text
Reviewed-by: Z
Refs: #123
Fixes #456
Signed-off-by: Developer Name
```

注意：

- `Refs: #123` 使用 `: ` 分隔符，value 是 `#123`。
- `Refs #123` 使用 ` #` 分隔符，解析后的 value 是 `123`；重组时由 separator 补回 `#`。
- value 可以跨行；后续普通文本属于当前 value，直到出现下一个合法 footer 起始行。
- 多词普通 token 写成 `Signed-off-by`，不能写成 `Signed off by`。
- 不要凭空生成身份、签名或 issue 编号。

## 合法示例

```text
docs: update changelog
```

```text
feat(parser): support tuple literals
```

```text
fix: prevent concurrent request races

Track the latest request identifier and discard stale responses.

Reviewed-by: Z
Refs: #123
```

```text
feat(api)!: remove the v1 endpoint

BREAKING CHANGE: clients must migrate to the v2 endpoint
```

自定义 type 也可以符合核心语法：

```text
security: rotate the signing key
```

## 核心规范没有要求什么

不要把下列常见风格当作 v1.0.0 的 MUST：

- type 只能取某个白名单；
- type 必须小写；
- description 必须首字母小写或使用祈使语气；
- description 不能以句号结尾；
- header 必须限制为 50、72 或其他固定字符数；
- scope 必须来自固定枚举；
- 所有变更都必须包含 scope、body 或 issue footer。

仓库可以明确增加这些规则。此时分别报告“核心规范合规性”和“项目策略合规性”。

FAQ 建议多种独立意图尽量拆成多次提交，但它不是编号规范中的 MUST。核心规范也没有定义 `revert` 的 SemVer 行为。

## 解析边界

- 语法校验器无法从消息文本证明 type 真是名词，也无法证明变更真的属于功能、bug 修复或 breaking change；结合 diff 审查第 1、2、3、11 条的语义。
- scope 是否真是描述代码区域的名词需要语义判断，正则只能检查括号位置与非空。
- body 与 footer 的分界依赖空行和合法 trailer 形式；自由格式 body 使完整文法存在固有歧义。
- 若类似 footer 的行没有在空行后开始，它可以只是 body 文本，不能可靠推断作者意图。
- 小写 `breaking change:` 可以是自由格式 body，`breaking-change:` 也可以只是普通 footer token；它们不构成合规 breaking marker，但不能仅凭文本相似就把整条消息判为语法无效。已知变更不兼容时，另行要求 `!` 或大写 breaking footer。
- 大小写不敏感表示解析器应接受 `FEAT: ...`；团队仍可另行要求统一小写。
- 全角冒号 `：`、缺少冒号后空格、空 description、`feat!(api): ...` 均不符合核心 header 结构。
- 随附 CLI 额外拒绝 NUL，并转义终端控制字符、`U+2028` 与 `U+2029`，用于避免 Git/C 字符串截断和日志伪造。这是工具集成安全策略，不是 v1.0.0 的规范性条款，报告时必须分层。
