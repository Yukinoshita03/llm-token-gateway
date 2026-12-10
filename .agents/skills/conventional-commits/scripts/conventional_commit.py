#!/usr/bin/env python3
"""Validate and parse Conventional Commits v1.0.0 messages.

The parser intentionally enforces only machine-checkable requirements from the
core specification. Repository policies such as a type allow-list, lowercase
headers, imperative mood, or subject-length limits belong in a separate layer.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
import unicodedata
from dataclasses import dataclass, field
from pathlib import Path
from typing import NoReturn, Optional, Sequence


HEADER_RE = re.compile(
    r"^(?P<type>[^\s():!]+)"
    r"(?:\((?P<scope>[^()\r\n]+)\))?"
    r"(?P<breaking>!)?"
    r": (?P<description>.*\S.*)$"
)
FOOTER_RE = re.compile(
    r"^(?P<token>BREAKING CHANGE|[\w-]+)"
    r"(?:: (?P<colon_value>.+)| #(?P<hash_value>.+))$",
    re.UNICODE,
)
BREAKING_TOKENS = {"BREAKING CHANGE", "BREAKING-CHANGE"}


@dataclass
class Diagnostic:
    code: str
    line: int
    message: str

    def as_dict(self) -> dict[str, object]:
        return {"code": self.code, "line": self.line, "message": self.message}


@dataclass
class Footer:
    token: str
    separator: str
    value: str
    line: int

    def as_dict(self) -> dict[str, object]:
        return {
            "token": self.token,
            "separator": self.separator,
            "value": self.value,
            "line": self.line,
        }


@dataclass
class ParsedCommit:
    type: Optional[str] = None
    scope: Optional[str] = None
    description: Optional[str] = None
    body: Optional[str] = None
    footers: list[Footer] = field(default_factory=list)
    header_breaking: bool = False
    breaking: bool = False

    def semver(self) -> Optional[str]:
        if self.breaking:
            return "MAJOR"
        if self.type is None:
            return None
        normalized_type = self.type.casefold()
        if normalized_type == "feat":
            return "MINOR"
        if normalized_type == "fix":
            return "PATCH"
        return None

    def as_dict(self) -> dict[str, object]:
        return {
            "type": self.type,
            "scope": self.scope,
            "description": self.description,
            "body": self.body,
            "footers": [footer.as_dict() for footer in self.footers],
            "header_breaking": self.header_breaking,
            "breaking": self.breaking,
        }


@dataclass
class ValidationResult:
    parsed: ParsedCommit = field(default_factory=ParsedCommit)
    errors: list[Diagnostic] = field(default_factory=list)

    @property
    def valid(self) -> bool:
        return not self.errors

    def as_dict(self) -> dict[str, object]:
        return {
            "valid": self.valid,
            "errors": [error.as_dict() for error in self.errors],
            "parsed": self.parsed.as_dict(),
            "semver": self.parsed.semver() if self.valid else None,
        }


def _parse_footer_line(line: str, line_number: int) -> Optional[Footer]:
    match = FOOTER_RE.fullmatch(line)
    if match is None:
        return None

    if match.group("colon_value") is not None:
        separator = ": "
        value = match.group("colon_value")
    else:
        separator = " #"
        value = match.group("hash_value")

    if not value.strip():
        return None

    return Footer(
        token=match.group("token"),
        separator=separator,
        value=value,
        line=line_number,
    )


def _is_paragraph_start(lines: list[str], index: int) -> bool:
    return index == 2 or (index > 0 and lines[index - 1] == "")


def _requires_terminal_escape(character: str) -> bool:
    category = unicodedata.category(character)
    return category.startswith("C") or category in {"Zl", "Zp"}


def _contains_unsafe_token_characters(value: str) -> bool:
    return any(_requires_terminal_escape(character) for character in value)


def _contains_letter_or_number(value: str) -> bool:
    return any(character.isalnum() for character in value)


def _terminal_safe(value: str) -> str:
    escaped: list[str] = []
    for character in value:
        if _requires_terminal_escape(character):
            codepoint = ord(character)
            width = 4 if codepoint <= 0xFFFF else 8
            prefix = "u" if width == 4 else "U"
            escaped.append(f"\\{prefix}{codepoint:0{width}x}")
        else:
            escaped.append(character)
    return "".join(escaped)


def validate_message(
    message: str,
    *,
    expect_type: Optional[str] = None,
    require_breaking: bool = False,
) -> ValidationResult:
    """Parse and validate one commit message.

    Semantic options let a caller enforce facts learned from a diff. They do not
    attempt to infer feature, fix, or compatibility semantics from text alone.
    """

    result = ValidationResult()
    parsed = result.parsed

    normalized = message.replace("\r\n", "\n").replace("\r", "\n")

    nul_index = normalized.find("\x00")
    if nul_index != -1:
        result.errors.append(
            Diagnostic(
                "E_INPUT_NUL",
                normalized.count("\n", 0, nul_index) + 1,
                "NUL is rejected for Git and C-string integration safety; this is an input-safety restriction, not a Conventional Commits v1.0.0 rule",
            )
        )
        return result

    normalized = normalized.rstrip("\n")

    if not normalized:
        result.errors.append(
            Diagnostic("E_EMPTY", 1, "commit message must not be empty")
        )
        return result

    lines = normalized.split("\n")
    header_match = HEADER_RE.fullmatch(lines[0])
    if header_match is None:
        result.errors.append(
            Diagnostic(
                "E_HEADER",
                1,
                "header must match type(scope)!: description; scope and ! are optional",
            )
        )
        return result

    parsed.type = header_match.group("type")
    parsed.scope = header_match.group("scope")
    parsed.description = header_match.group("description")
    parsed.header_breaking = header_match.group("breaking") == "!"

    if (
        _contains_unsafe_token_characters(parsed.type)
        or not _contains_letter_or_number(parsed.type)
    ):
        result.errors.append(
            Diagnostic(
                "E_TYPE_TOKEN",
                1,
                "type must be a noun-like token containing a letter or number and no control or line-separator characters; semantic noun validation requires change context",
            )
        )

    if parsed.scope is not None and not parsed.scope.strip():
        result.errors.append(
            Diagnostic("E_SCOPE", 1, "scope must not be empty or whitespace-only")
        )
    elif parsed.scope is not None and (
        _contains_unsafe_token_characters(parsed.scope)
        or not _contains_letter_or_number(parsed.scope)
    ):
        result.errors.append(
            Diagnostic(
                "E_SCOPE",
                1,
                "scope must be a noun-like code-area label containing a letter or number and no control or line-separator characters",
            )
        )

    if len(lines) > 1 and lines[1] != "":
        result.errors.append(
            Diagnostic(
                "E_SECTION_SEPARATOR",
                2,
                "body or footer must begin after a blank line following the header",
            )
        )
    elif len(lines) > 2:
        footer_start: Optional[int] = None

        for index in range(2, len(lines)):
            if not _is_paragraph_start(lines, index):
                continue

            line = lines[index]
            footer = _parse_footer_line(line, index + 1)

            if footer is not None and footer_start is None:
                footer_start = index

        if footer_start is None:
            parsed.body = "\n".join(lines[2:]) or None
        else:
            body_lines = lines[2:footer_start]
            while body_lines and body_lines[-1] == "":
                body_lines.pop()
            parsed.body = "\n".join(body_lines) or None

            current_footer: Optional[Footer] = None
            for index in range(footer_start, len(lines)):
                footer = _parse_footer_line(lines[index], index + 1)
                if footer is not None:
                    if (
                        footer.token in BREAKING_TOKENS
                        and footer.separator != ": "
                    ):
                        result.errors.append(
                            Diagnostic(
                                "E_BREAKING_FOOTER_SEPARATOR",
                                index + 1,
                                "breaking footer requires the ': ' separator",
                            )
                        )
                    parsed.footers.append(footer)
                    current_footer = footer
                elif current_footer is not None:
                    current_footer.value += "\n" + lines[index]

    footer_breaking = any(
        footer.token in BREAKING_TOKENS and footer.separator == ": "
        for footer in parsed.footers
    )
    parsed.breaking = parsed.header_breaking or footer_breaking

    if expect_type is not None and parsed.type.casefold() != expect_type.casefold():
        result.errors.append(
            Diagnostic(
                "E_EXPECTED_TYPE",
                1,
                f"expected type {expect_type!r}, found {parsed.type!r}",
            )
        )

    if require_breaking and not parsed.breaking:
        result.errors.append(
            Diagnostic(
                "E_BREAKING_REQUIRED",
                1,
                "the known compatibility impact requires ! or an uppercase breaking footer",
            )
        )

    return result


def _input_error(error: BaseException) -> NoReturn:
    print(f"INPUT ERROR: {_terminal_safe(str(error))}", file=sys.stderr)
    raise SystemExit(2) from error


def _read_stdin_utf8() -> str:
    try:
        return sys.stdin.buffer.read().decode("utf-8", errors="strict")
    except UnicodeError as error:
        _input_error(error)


def _require_utf8_scalar_text(value: str) -> str:
    try:
        value.encode("utf-8", errors="strict")
    except UnicodeError as error:
        _input_error(error)
    return value


def _read_message(args: argparse.Namespace, parser: argparse.ArgumentParser) -> str:
    if args.file is not None and args.message is not None:
        parser.error("MESSAGE and --file are mutually exclusive")

    if args.file is None:
        if args.message is not None:
            return _require_utf8_scalar_text(args.message)
        return _read_stdin_utf8()

    if args.file == "-":
        return _read_stdin_utf8()

    try:
        return Path(args.file).read_text(encoding="utf-8")
    except (OSError, UnicodeError) as error:
        _input_error(error)


def _build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="Validate a Conventional Commits v1.0.0 message."
    )
    parser.add_argument(
        "message",
        nargs="?",
        help="message text; read UTF-8 text from stdin when omitted",
    )
    parser.add_argument("--file", metavar="PATH", help="read message from PATH or -")
    parser.add_argument("--json", action="store_true", help="emit structured JSON")
    parser.add_argument(
        "--expect-type",
        metavar="TYPE",
        help="require a type established from the change semantics",
    )
    parser.add_argument(
        "--require-breaking",
        action="store_true",
        help="require a breaking marker established from compatibility analysis",
    )
    return parser


def main(argv: Optional[Sequence[str]] = None) -> int:
    parser = _build_parser()
    args = parser.parse_args(argv)
    message = _read_message(args, parser)
    result = validate_message(
        message,
        expect_type=args.expect_type,
        require_breaking=args.require_breaking,
    )

    if args.json:
        print(json.dumps(result.as_dict(), ensure_ascii=True, indent=2))
    elif result.valid:
        scope = result.parsed.scope if result.parsed.scope is not None else "-"
        semver = result.parsed.semver() or "UNSPECIFIED"
        breaking = "yes" if result.parsed.breaking else "no"
        print("VALID: machine-checkable Conventional Commit v1.0.0 structure")
        print(
            f"type={_terminal_safe(result.parsed.type)} "
            f"scope={_terminal_safe(scope)} "
            f"breaking={breaking} semver={semver}"
        )
    else:
        if any(error.code.startswith("E_INPUT_") for error in result.errors):
            print(
                "REJECTED: unsafe or unsupported input "
                "(separate from Conventional Commits v1.0.0 compliance)"
            )
        else:
            print("INVALID: Conventional Commit v1.0.0")
        for error in result.errors:
            print(f"[{error.code}] line {error.line}: {error.message}")

    return 0 if result.valid else 1


if __name__ == "__main__":
    raise SystemExit(main())
