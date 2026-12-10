#!/usr/bin/env python3
"""Regression tests for the Conventional Commits v1.0.0 validator."""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


SCRIPT_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(SCRIPT_DIR))

from conventional_commit import validate_message  # noqa: E402


class ValidationTests(unittest.TestCase):
    def assert_valid(self, message: str, **kwargs: object):
        result = validate_message(message, **kwargs)
        self.assertTrue(
            result.valid,
            msg="; ".join(error.message for error in result.errors),
        )
        return result

    def assert_invalid(self, message: str, code: str, **kwargs: object):
        result = validate_message(message, **kwargs)
        self.assertFalse(result.valid)
        self.assertIn(code, {error.code for error in result.errors})
        return result

    def test_simple_fix(self) -> None:
        result = self.assert_valid("fix: prevent stale reads")
        self.assertEqual(result.parsed.type, "fix")
        self.assertEqual(result.parsed.semver(), "PATCH")

    def test_feature_with_scope(self) -> None:
        result = self.assert_valid("feat(parser): support tuple literals")
        self.assertEqual(result.parsed.scope, "parser")
        self.assertEqual(result.parsed.semver(), "MINOR")

    def test_unicode_description(self) -> None:
        self.assert_valid("fix(解析器): 修复连续空格导致的解析错误")

    def test_custom_type_is_allowed(self) -> None:
        result = self.assert_valid("security: rotate the signing key")
        self.assertIsNone(result.parsed.semver())

    def test_type_must_be_noun_like(self) -> None:
        self.assert_invalid("+++: rotate the signing key", "E_TYPE_TOKEN")

    def test_type_parsing_is_case_insensitive(self) -> None:
        result = self.assert_valid("FeAt: expose the metrics endpoint")
        self.assertEqual(result.parsed.semver(), "MINOR")

    def test_terminal_newline_and_crlf_are_allowed(self) -> None:
        message = "fix: avoid a race\r\n\r\nExplain the ordering.\r\n"
        result = self.assert_valid(message)
        self.assertEqual(result.parsed.body, "Explain the ordering.")

    def test_body_requires_blank_line(self) -> None:
        self.assert_invalid(
            "fix: avoid a race\nExplain the ordering.",
            "E_SECTION_SEPARATOR",
        )

    def test_empty_message_is_invalid(self) -> None:
        self.assert_invalid("\n", "E_EMPTY")

    def test_nul_is_rejected_as_input_safety_not_core_spec(self) -> None:
        messages = (
            "fix: harmless\x00hidden",
            "fix: harmless\n\nbody\x00hidden",
            "fix: harmless\n\nRefs: value\x00hidden",
        )
        for message in messages:
            with self.subTest(message=message):
                result = self.assert_invalid(message, "E_INPUT_NUL")
                self.assertIn("not a Conventional Commits", result.errors[0].message)

    def test_header_requires_ascii_colon_and_space(self) -> None:
        for message in ("feat:add parser", "feat：add parser", "feat:"):
            with self.subTest(message=message):
                self.assert_invalid(message, "E_HEADER")

    def test_scope_and_bang_positions(self) -> None:
        self.assert_valid("feat!: remove the legacy API")
        self.assert_valid("feat(api)!: remove the v1 endpoint")
        self.assert_invalid("feat!(api): remove the v1 endpoint", "E_HEADER")
        self.assert_invalid("feat(): add parser", "E_HEADER")

    def test_breaking_footer(self) -> None:
        message = (
            "feat: replace the configuration format\n\n"
            "BREAKING CHANGE: version 1 files are no longer accepted"
        )
        result = self.assert_valid(message)
        self.assertTrue(result.parsed.breaking)
        self.assertEqual(result.parsed.semver(), "MAJOR")

    def test_breaking_hyphen_synonym(self) -> None:
        message = (
            "fix: align the wire format\n\n"
            "BREAKING-CHANGE: decoders must accept the new frame header"
        )
        result = self.assert_valid(message)
        self.assertTrue(result.parsed.breaking)

    def test_bang_and_footer_can_coexist(self) -> None:
        message = (
            "feat(api)!: remove the v1 endpoint\n\n"
            "BREAKING CHANGE: migrate clients to v2"
        )
        result = self.assert_valid(message)
        self.assertTrue(result.parsed.header_breaking)
        self.assertEqual(len(result.parsed.footers), 1)

    def test_lowercase_breaking_text_is_not_a_breaking_marker(self) -> None:
        body_result = self.assert_valid(
            "docs: quote the legacy UI\n\n"
            "breaking change: is the literal label shown by the UI"
        )
        self.assertFalse(body_result.parsed.breaking)

        footer_result = self.assert_valid(
            "feat: remove v1\n\nRefs: #819\n"
            "breaking-change: migrate to v2"
        )
        self.assertFalse(footer_result.parsed.breaking)
        self.assertEqual(len(footer_result.parsed.footers), 2)

        self.assert_invalid(
            "feat: remove v1\n\nbreaking change: migrate to v2",
            "E_BREAKING_REQUIRED",
            require_breaking=True,
        )

    def test_breaking_footer_requires_colon_separator(self) -> None:
        self.assert_invalid(
            "feat: remove v1\n\nBREAKING-CHANGE #migrate-to-v2",
            "E_BREAKING_FOOTER_SEPARATOR",
        )

    def test_multiple_and_multiline_footers(self) -> None:
        message = (
            "fix: prevent concurrent request races\n\n"
            "Track the latest request and discard stale responses.\n\n"
            "Reviewed-by: Z\n"
            "Review covered the memory-ordering argument.\n"
            "Refs: #123"
        )
        result = self.assert_valid(message)
        self.assertEqual(result.parsed.body, "Track the latest request and discard stale responses.")
        self.assertEqual(len(result.parsed.footers), 2)
        self.assertIn("memory-ordering", result.parsed.footers[0].value)
        self.assertEqual(result.parsed.footers[1].value, "#123")

    def test_hash_footer_separator(self) -> None:
        result = self.assert_valid("fix: close the leak\n\nRefs #456")
        self.assertEqual(result.parsed.footers[0].separator, " #")
        self.assertEqual(result.parsed.footers[0].value, "456")

    def test_semantic_expectations(self) -> None:
        self.assert_valid("FIX: restore retries", expect_type="fix")
        self.assert_invalid(
            "docs: explain retries",
            "E_EXPECTED_TYPE",
            expect_type="fix",
        )
        self.assert_invalid(
            "feat: replace the API",
            "E_BREAKING_REQUIRED",
            require_breaking=True,
        )


class CliTests(unittest.TestCase):
    def run_cli(self, *arguments: str, stdin: str = "") -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [sys.executable, str(SCRIPT_DIR / "conventional_commit.py"), *arguments],
            input=stdin,
            text=True,
            capture_output=True,
            check=False,
        )

    def test_json_from_stdin(self) -> None:
        completed = self.run_cli("--json", stdin="feat(ui): add compact mode")
        self.assertEqual(completed.returncode, 0, completed.stderr)
        payload = json.loads(completed.stdout)
        self.assertTrue(payload["valid"])
        self.assertEqual(payload["parsed"]["scope"], "ui")
        self.assertEqual(payload["semver"], "MINOR")

    def test_invalid_exit_status(self) -> None:
        completed = self.run_cli("feat:missing-space")
        self.assertEqual(completed.returncode, 1)
        self.assertIn("E_HEADER", completed.stdout)

    def test_plain_text_success_output(self) -> None:
        completed = self.run_cli("fix(net): avoid stale routes")
        self.assertEqual(completed.returncode, 0, completed.stderr)
        self.assertIn("machine-checkable", completed.stdout)
        self.assertIn("semver=PATCH", completed.stdout)

    def test_file_and_dash_input(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            message_path = Path(directory) / "message.txt"
            message_path.write_text("docs: explain the parser", encoding="utf-8")
            completed = self.run_cli("--file", str(message_path))
            self.assertEqual(completed.returncode, 0, completed.stderr)

        completed = self.run_cli("--file", "-", stdin="fix: close the leak")
        self.assertEqual(completed.returncode, 0, completed.stderr)

    def test_message_and_file_are_mutually_exclusive(self) -> None:
        completed = self.run_cli("--file", "-", "fix: close the leak")
        self.assertEqual(completed.returncode, 2)

    def test_invalid_utf8_stdin_is_an_input_error(self) -> None:
        completed = subprocess.run(
            [
                sys.executable,
                str(SCRIPT_DIR / "conventional_commit.py"),
                "--json",
            ],
            input=b"fix\xff: x",
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            check=False,
        )
        self.assertEqual(completed.returncode, 2)
        completed.stdout.decode("utf-8")
        completed.stderr.decode("utf-8")

    def test_invalid_utf8_file_is_an_input_error(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            message_path = Path(directory) / "message.txt"
            message_path.write_bytes(b"fix\xff: x")
            completed = self.run_cli("--file", str(message_path))
        self.assertEqual(completed.returncode, 2)
        self.assertIn("INPUT ERROR", completed.stderr)

    def test_control_characters_cannot_inject_terminal_output(self) -> None:
        completed = self.run_cli("\x1b[2Jevil: harmless")
        self.assertEqual(completed.returncode, 1)
        self.assertNotIn("\x1b", completed.stdout)
        self.assertNotIn("\x1b", completed.stderr)
        self.assertIn("E_TYPE_TOKEN", completed.stdout)

    def test_unicode_line_separators_cannot_inject_terminal_output(self) -> None:
        for separator in ("\u2028", "\u2029"):
            with self.subTest(separator=repr(separator)):
                completed = self.run_cli(f"fix(api{separator}FORGED): ok")
                self.assertEqual(completed.returncode, 1)
                self.assertNotIn(separator, completed.stdout)
                self.assertNotIn(separator, completed.stderr)
                self.assertIn("E_SCOPE", completed.stdout)

    def test_nul_cli_error_is_separate_from_core_compliance(self) -> None:
        completed = self.run_cli(stdin="fix: harmless\x00hidden")
        self.assertEqual(completed.returncode, 1)
        self.assertIn("REJECTED: unsafe or unsupported input", completed.stdout)
        self.assertIn("E_INPUT_NUL", completed.stdout)

    def test_cli_semantic_switches(self) -> None:
        expected = self.run_cli("--expect-type", "fix", "docs: explain retries")
        self.assertEqual(expected.returncode, 1)
        self.assertIn("E_EXPECTED_TYPE", expected.stdout)

        breaking = self.run_cli(
            "--require-breaking",
            "feat: replace the API",
        )
        self.assertEqual(breaking.returncode, 1)
        self.assertIn("E_BREAKING_REQUIRED", breaking.stdout)


if __name__ == "__main__":
    unittest.main()
