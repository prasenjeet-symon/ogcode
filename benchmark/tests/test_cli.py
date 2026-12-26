"""End-to-end CLI tests for ``run_benchmark.py``.

Every invocation is either ``--list-configs``, ``--help``, ``--version`` or
``--dry-run``, and every child gets a provider-scrubbed environment.  A real
run is only exercised up to the missing-key guard, before ``runner.run`` is
reached, so these tests never make a network call.
"""

from __future__ import annotations

import json
import os
import pathlib
import sys
import tempfile
import unittest

try:
    from . import support
except ImportError:
    import support

from benchlib import config


class CliTestCase(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.tmp = pathlib.Path(self._tmp.name)

    def run_cli(self, *args: str, env=None):
        return support.run_cli(*args, env=env)

    def _zero_priced_config(self) -> pathlib.Path:
        data = {
            "provider": {"kind": "openai", "api_key_env": "OPENAI_API_KEY"},
            "model": {
                "id": "zero-priced-model",
                "pricing": {"input": 0.0, "output": 0.0},
            },
            "run": {"tasks": ["ollama-quant-policy"], "agents": ["ogcode"], "reps": 1},
        }
        return support.write_config(self.tmp, data, "zero-priced.json")

    def assert_ok(self, proc) -> None:
        self.assertEqual(
            proc.returncode,
            0,
            msg=f"stdout:\n{proc.stdout}\nstderr:\n{proc.stderr}",
        )

    def assert_failed(self, proc, message: str) -> None:
        self.assertNotEqual(proc.returncode, 0)
        combined = proc.stdout + proc.stderr
        self.assertIn(message, combined)


class MetaCommandsTest(CliTestCase):
    def test_list_configs(self) -> None:
        proc = self.run_cli("--list-configs")
        self.assert_ok(proc)
        lines = [line for line in proc.stdout.splitlines() if line.strip()]
        self.assertEqual(
            sorted(line.split()[0] for line in lines),
            [
                "anthropic",
                "custom-openai-compatible",
                "meta-muse-ember-1.1",
                "meta-muse-ember-1.1-medium",
                "ollama-cloud",
                "ollama-cloud-deepseek",
                "ollama-cloud-deepseek-priced",
                "ollama-quant-policy",
                "openai",
                "openrouter",
                "openrouter-deepseek",
                "telegraf-suite",
            ],
        )
        self.assertIn("model=muse-ember-1.1", proc.stdout)
        self.assertIn("model=glm-5.3-flash", proc.stdout)
        self.assertIn("model=deepseek/deepseek-v4.1-flash", proc.stdout)
        self.assertIn("model=gpt-5.1", proc.stdout)
        self.assertNotIn("INVALID", proc.stdout)
        self.assertEqual(proc.stderr, "")

    def test_version(self) -> None:
        proc = self.run_cli("--version")
        self.assert_ok(proc)
        self.assertEqual(proc.stdout.strip(), f"ogcode-benchmark {support.VERSION}")

    def test_help_lists_the_documented_flags(self) -> None:
        proc = self.run_cli("--help")
        self.assert_ok(proc)
        for flag in (
            "--config",
            "--list-configs",
            "--tasks",
            "--agents",
            "--reps",
            "--jobs",
            "--model",
            "--allow-zero-price",
            "--resume",
            "--ogcode-model",
            "--opencode-model",
            "--timeout",
            "--verify-timeout",
            "--index-timeout",
            "--out",
            "--pricing",
            "--dry-run",
        ):
            with self.subTest(flag=flag):
                self.assertIn(flag, proc.stdout)
        self.assertIn("Presets:", proc.stdout)


class DryRunTest(CliTestCase):
    def test_ollama_cloud_plan(self) -> None:
        proc = self.run_cli("--config", "ollama-cloud", "--dry-run")
        self.assert_ok(proc)
        out = proc.stdout
        self.assertIn(f"ogcode-benchmark {support.VERSION}", out)
        self.assertIn(
            f"config           ollama-cloud ({support.CONFIGS_DIR / 'ollama-cloud.json'})",
            out,
        )
        self.assertIn("provider         ollama-cloud — Ollama Cloud", out)
        self.assertIn("base URL         https://ollama.com/v1", out)
        self.assertIn("api key          OLLAMA_API_KEY=<missing>", out)
        self.assertIn("ogcode slot      openai", out)
        self.assertIn("opencode         ollama-cloud (built-in)", out)
        self.assertIn("model            glm-5.3-flash", out)
        self.assertIn(
            "price            input $0.15/M, output $0.5/M, cache-read $0.03/M, cache-write $0.1875/M (est. 1.25x input) (source: config)",
            out,
        )
        self.assertIn(
            "tasks            ollama-quant-policy",
            out,
        )
        self.assertIn("agents           ogcode, opencode", out)
        self.assertIn("reps             5", out)
        self.assertIn("jobs             1", out)
        self.assertIn("timeouts         run=600s verify=300s index=900s", out)
        self.assertIn(
            f"out              {(config.PACKAGE_ROOT / 'results/ollama-cloud').resolve()}",
            out,
        )
        self.assertIn("commands (task prompt abbreviated):", out)
        self.assertIn(
            "ogcode run --model glm-5.3-flash --output-format json --yes '<task prompt>'",
            out,
        )
        self.assertIn(
            "opencode run --model ollama-cloud/glm-5.3-flash --format json --auto --print-logs --log-level INFO '<task prompt>'",
            out,
        )
        self.assertIn("warnings:", out)
        self.assertIn(
            "- OLLAMA_API_KEY is not set; a real run will stop here", out
        )
        self.assertIn("Dry run only: no model calls were made.", out)
        self.assertNotIn("no price for this model", out)

    def test_openrouter_plan(self) -> None:
        proc = self.run_cli("--config", "openrouter", "--dry-run")
        self.assert_ok(proc)
        out = proc.stdout
        self.assertIn("provider         openrouter — OpenRouter", out)
        self.assertIn("base URL         https://openrouter.ai/api/v1", out)
        self.assertIn("api key          OPENROUTER_API_KEY=<missing>", out)
        self.assertIn("model            z-ai/glm-4.6", out)
        self.assertIn(
            "price            input $0.5/M, output $2/M, cache-read $0.1/M, cache-write $0.625/M (est. 1.25x input) (source: config)",
            out,
        )
        self.assertIn(
            "opencode run --model openrouter/z-ai/glm-4.6 "
            "--format json --auto --print-logs --log-level INFO '<task prompt>'",
            out,
        )

    def test_anthropic_plan_uses_the_native_slot(self) -> None:
        proc = self.run_cli("--config", "anthropic", "--dry-run")
        self.assert_ok(proc)
        out = proc.stdout
        self.assertIn("provider         anthropic — Anthropic", out)
        self.assertIn("api key          ANTHROPIC_API_KEY=<missing>", out)
        self.assertIn("ogcode slot      anthropic", out)
        self.assertIn("opencode         anthropic (built-in)", out)
        self.assertNotIn("base URL", out)
        self.assertIn(
            "ogcode run --model claude-sonnet-4-5 --output-format json --yes",
            out,
        )

    def test_custom_endpoint_warns_about_key_and_price(self) -> None:
        proc = self.run_cli(
            "--config", "custom-openai-compatible", "--dry-run"
        )
        self.assert_ok(proc)
        out = proc.stdout
        self.assertIn("provider         custom — Custom OpenAI-compatible endpoint", out)
        self.assertIn("base URL         https://your-endpoint.example/v1", out)
        self.assertIn("api key          BENCHMARK_API_KEY=<missing>", out)
        self.assertIn(
            "opencode         benchmark (generated temp config)", out
        )
        self.assertIn("model            your-model-id", out)
        self.assertIn("price            missing (source: missing)", out)
        self.assertIn(
            "- BENCHMARK_API_KEY is not set; a real run will stop here", out
        )
        self.assertIn(
            "- no price for this model in the config or pricing.json; "
            "a real run will stop here",
            out,
        )

    def test_present_key_is_reported_without_printing_it(self) -> None:
        secret = "sk-test-value-must-not-leak"
        proc = self.run_cli(
            "--config",
            "ollama-cloud",
            "--dry-run",
            env=support.cli_env(OLLAMA_API_KEY=secret),
        )
        self.assert_ok(proc)
        self.assertIn("api key          OLLAMA_API_KEY=<set>", proc.stdout)
        self.assertNotIn(secret, proc.stdout + proc.stderr)
        self.assertNotIn("OLLAMA_API_KEY is not set", proc.stdout)

    def test_path_selection(self) -> None:
        path = support.CONFIGS_DIR / "openrouter.json"
        proc = self.run_cli("--config", str(path), "--dry-run")
        self.assert_ok(proc)
        self.assertIn(f"config           openrouter ({path})", proc.stdout)

    def test_task_and_agent_overrides(self) -> None:
        proc = self.run_cli(
            "--config",
            "ollama-cloud",
            "--tasks",
            "ollama-quant-policy",
            "--agents",
            "ogcode",
            "--dry-run",
        )
        self.assert_ok(proc)
        out = proc.stdout
        self.assertIn("tasks            ollama-quant-policy", out)
        self.assertIn("agents           ogcode", out)
        self.assertNotIn("agents           ogcode, opencode", out)
        self.assertIn("  ogcode ", out)
        self.assertNotIn("  opencode ", out)

    def test_all_tasks_override(self) -> None:
        proc = self.run_cli(
            "--config", "ollama-cloud", "--tasks", "all", "--dry-run"
        )
        self.assert_ok(proc)
        self.assertIn("tasks            ollama-quant-policy", proc.stdout)

    def test_model_override_clears_agent_models(self) -> None:
        proc = self.run_cli(
            "--config",
            "ollama-cloud",
            "--model",
            "replacement-model",
            "--dry-run",
        )
        self.assert_ok(proc)
        out = proc.stdout
        self.assertIn("model            replacement-model", out)
        self.assertIn(
            "ogcode run --model replacement-model --output-format json --yes",
            out,
        )
        self.assertIn(
            "opencode run --model ollama-cloud/replacement-model "
            "--format json --auto --print-logs --log-level INFO",
            out,
        )

    def test_explicit_output_directory(self) -> None:
        out_dir = (self.tmp / "cli-out").resolve()
        proc = self.run_cli(
            "--config", "ollama-cloud", "--out", str(out_dir), "--dry-run"
        )
        self.assert_ok(proc)
        self.assertIn(f"out              {out_dir}", proc.stdout)

    def test_explicit_pricing_table(self) -> None:
        pricing = self.tmp / "prices.json"
        pricing.write_text(
            json.dumps(
                {"models": {"replacement-model": {"input": 1.0, "output": 2.0}}}
            )
        )
        proc = self.run_cli(
            "--config",
            "custom-openai-compatible",
            "--model",
            "replacement-model",
            "--pricing",
            str(pricing),
            "--dry-run",
        )
        self.assert_ok(proc)
        out = proc.stdout
        self.assertIn(
            f"price            input $1/M, output $2/M, cache-read $0.1/M (est. 0.10x input), cache-write $1.25/M (est. 1.25x input) (source: {pricing.resolve()})", out
        )
        self.assertNotIn("no price for this model", out)

    def test_reps_and_jobs_overrides(self) -> None:
        proc = self.run_cli(
            "--config",
            "ollama-cloud",
            "--reps",
            "2",
            "--jobs",
            "3",
            "--dry-run",
        )
        self.assert_ok(proc)
        self.assertIn("reps             2", proc.stdout)
        self.assertIn("jobs             3", proc.stdout)

    def test_duplicate_agents_and_tasks_are_deduped(self) -> None:
        proc = self.run_cli(
            "--config",
            "ollama-cloud",
            "--tasks",
            "ollama-quant-policy,ollama-quant-policy",
            "--agents",
            "ogcode,ogcode",
            "--dry-run",
        )
        self.assert_ok(proc)
        out = proc.stdout
        self.assertIn("agents           ogcode", out)
        self.assertNotIn("agents           ogcode, ogcode", out)
        self.assertEqual(out.count("  ogcode "), 1)

    def test_model_override_clears_embedded_pricing(self) -> None:
        # ollama-cloud embeds a price for glm-5.3-flash; --model must clear
        # it so the new id resolves (here: missing) instead of inheriting
        # the old model's 0.15/0.5 rates.
        proc = self.run_cli(
            "--config", "ollama-cloud", "--model", "replacement-model", "--dry-run"
        )
        self.assert_ok(proc)
        out = proc.stdout
        self.assertIn("price            missing (source: missing)", out)
        self.assertNotIn("input $0.15/M", out)
        self.assertNotIn("source: config", out)

    def test_zero_price_dry_run_warns_but_succeeds(self) -> None:
        proc = self.run_cli(
            "--config", str(self._zero_priced_config()), "--dry-run"
        )
        self.assert_ok(proc)
        self.assertIn("price is all zero", proc.stdout)
        self.assertIn("unless --allow-zero-price is passed", proc.stdout)

    def test_dry_run_performs_no_real_run(self) -> None:
        # Scrub every provider credential and point both binaries at Python:
        # a dry run must still succeed, which proves it never invokes them.
        proc = self.run_cli(
            "--config",
            "ollama-cloud",
            "--ogcode",
            sys.executable,
            "--opencode",
            sys.executable,
            "--dry-run",
            env=support.cli_env(),
        )
        self.assert_ok(proc)
        self.assertIn("Dry run only: no model calls were made.", proc.stdout)


class CliErrorTest(CliTestCase):
    def test_unknown_config(self) -> None:
        proc = self.run_cli("--config", "not-a-preset", "--dry-run")
        self.assert_failed(proc, "unknown config 'not-a-preset'")
        self.assertIn("available presets:", proc.stderr)

    def test_missing_config_path(self) -> None:
        proc = self.run_cli(
            "--config", "no/such/config.json", "--dry-run"
        )
        self.assert_failed(proc, "config file not found: no/such/config.json")

    def test_default_config_is_ollama_quant_policy(self) -> None:
        proc = self.run_cli("--dry-run")
        self.assert_ok(proc)
        out = proc.stdout
        self.assertIn(
            f"config           ollama-quant-policy ({support.CONFIGS_DIR / 'ollama-quant-policy.json'})",
            out,
        )
        self.assertIn("provider         custom — Meta Model API", out)
        self.assertIn("base URL         https://api.meta.ai/v1", out)
        self.assertIn("api key          META_API_KEY=<missing>", out)
        self.assertIn("model            muse-ember-1.1", out)
        self.assertIn("tasks            ollama-quant-policy", out)
        self.assertIn("reps             3", out)
        self.assertIn("timeouts         run=1500s verify=600s index=900s", out)
        self.assertIn(
            f"out              {(config.PACKAGE_ROOT / 'results/ollama-quant-policy').resolve()}",
            out,
        )

    def test_unknown_task(self) -> None:
        proc = self.run_cli(
            "--config",
            "ollama-cloud",
            "--tasks",
            "ollama-quant-policy,not-a-task",
            "--dry-run",
        )
        self.assert_failed(proc, "unknown task(s) or suite(s): not-a-task")
        self.assertIn("available:", proc.stderr)

    def test_unknown_agent(self) -> None:
        proc = self.run_cli(
            "--config", "ollama-cloud", "--agents", "ogcode,gemini", "--dry-run"
        )
        self.assert_failed(proc, "unknown agent(s): gemini")

    def test_empty_agents(self) -> None:
        proc = self.run_cli(
            "--config", "ollama-cloud", "--agents", " , ", "--dry-run"
        )
        self.assert_failed(proc, "--agents must name at least one agent")

    def test_non_positive_numbers(self) -> None:
        for flag in ("--reps", "--jobs", "--timeout", "--verify-timeout", "--index-timeout"):
            with self.subTest(flag=flag):
                proc = self.run_cli(
                    "--config", "ollama-cloud", flag, "0", "--dry-run"
                )
                self.assert_failed(
                    proc, f"{flag} must be a positive integer"
                )

    def test_real_run_stops_before_network_without_a_key(self) -> None:
        proc = self.run_cli(
            "--config",
            "ollama-cloud",
            "--tasks",
            "ollama-quant-policy",
            "--out",
            str(self.tmp / "out"),
            "--ogcode",
            sys.executable,
            "--opencode",
            sys.executable,
            env=support.cli_env(),
        )
        self.assert_failed(proc, "OLLAMA_API_KEY is not set")
        self.assertNotIn("Dry run only", proc.stdout)
        self.assertFalse((self.tmp / "out").exists())

    def test_real_run_zero_price_gate(self) -> None:
        # With a (fake) key present, a real run on an all-zero price must stop
        # at the gate before any binary is resolved or run; dry-run still OK.
        path = self._zero_priced_config()
        fake_env = support.cli_env(OPENAI_API_KEY="sk-test-fake")
        proc = self.run_cli(
            "--config", str(path), "--out", str(self.tmp / "zero-out"), env=fake_env
        )
        # The embedded zero price is rejected at load; the CLI gate is the
        # second line of defence for prices resolved from a table.
        self.assert_failed(proc, "must not be all zero")
        self.assertIn("--allow-zero-price", proc.stderr + proc.stdout)
        self.assertNotIn("Dry run only", proc.stdout)

        proc = self.run_cli("--config", str(path), "--dry-run", env=fake_env)
        self.assert_ok(proc)

    def test_jobs_above_cap_is_rejected(self) -> None:
        cap = max(1, (os.cpu_count() or 2) // 2)
        proc = self.run_cli(
            "--config", "ollama-cloud", "--jobs", str(cap + 1), "--dry-run"
        )
        self.assert_failed(proc, f"--jobs must be at most {cap}")


if __name__ == "__main__":
    unittest.main()
