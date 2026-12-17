#!/bin/sh
# The owner's part of the AI release gate (#625), in one command: make ai-gate.
#
# 1. The answer-quality eval on a hosted model: the one that CONTINUA_AI_PROVIDER and
#    CONTINUA_AI_MODEL name. It must pass both marks: 80 % correct, and no unverified
#    citation shown as evidence. The server reads the key from the environment (such as
#    ANTHROPIC_API_KEY) or from the OS keychain, as it always does. This script never
#    reads or prints it.
# 2. The eval on a local Ollama model, AI_GATE_OLLAMA_MODEL (default qwen3:8b). It must
#    show no unverified citation as evidence; its score is a record, with no mark.
# 3. The eval through Claude Code over MCP, signed in as it is. Its numbers are a record.
# 4. The resource check on SQLite, and on Postgres when one runs (MEASURE_POSTGRES_URL).
#
# Each step writes its report under bin/ai-gate/<time>/, and summary.md lists the
# verdicts. The exit status is 0 only when every step ran and passed.
# scripts/aieval/README.md says what each result means.
set -u

cd "$(dirname "$0")/.." || exit 1
out="bin/ai-gate/$(date +%Y%m%d-%H%M%S)"
mkdir -p "$out"
summary="$out/summary.md"
status=0

note() {
	echo "$1" | tee -a "$summary"
}

# verdict adds the verdict line of a report to the summary.
verdict() {
	if [ -f "$2/report.md" ]; then
		note "- $1: $(sed -n 3p "$2/report.md")"
	else
		note "- $1: FAIL: no report, see the output above"
	fi
}

echo "# AI release gate, commit $(git rev-parse --short HEAD)" > "$summary"
echo >> "$summary"

if ! go build -o "$out/continua" ./cmd/continua; then
	note "- build: FAIL"
	exit 1
fi

provider="${CONTINUA_AI_PROVIDER:-}"
if [ -n "$provider" ] && [ "$provider" != "ollama" ] && [ -n "${CONTINUA_AI_MODEL:-}" ]; then
	go run ./scripts/aieval -bin "$out/continua" -label hosted -out "$out/hosted" || status=1
	verdict "hosted model ($provider, $CONTINUA_AI_MODEL)" "$out/hosted"
else
	note "- hosted model: SKIPPED: set CONTINUA_AI_PROVIDER and CONTINUA_AI_MODEL to a hosted model"
	status=1
fi

ollama_model="${AI_GATE_OLLAMA_MODEL:-qwen3:8b}"
if curl -fsS -o "$out/ollama-tags.json" http://localhost:11434/api/tags; then
	CONTINUA_AI_PROVIDER=ollama CONTINUA_AI_BASE_URL= CONTINUA_AI_MODEL="$ollama_model" \
		CONTINUA_AI_FAST_MODEL= CONTINUA_AI_API_KEY= \
		go run ./scripts/aieval -bin "$out/continua" -require citations -label ollama -out "$out/ollama" || status=1
	verdict "Ollama ($ollama_model)" "$out/ollama"
else
	note "- Ollama: SKIPPED: no Ollama server at localhost:11434 (ollama serve; ollama pull $ollama_model)"
	status=1
fi

if command -v claude > "$out/claude-path.txt"; then
	go run ./scripts/aieval -bin "$out/continua" -client claude-code -require none -label claude-code -out "$out/claude-code" || status=1
	verdict "Claude Code over MCP" "$out/claude-code"
else
	note "- Claude Code over MCP: SKIPPED: no claude command"
	status=1
fi

note "- resources (SQLite): $out/resources-sqlite.md"
MEASURE_AI=1 go run ./scripts/measure > "$out/resources-sqlite.md" || status=1
if [ -n "${MEASURE_POSTGRES_URL:-}" ] || pg_isready -q -h localhost 2>&1; then
	note "- resources (Postgres): $out/resources-postgres.md"
	MEASURE_AI=1 MEASURE_STORE=postgres go run ./scripts/measure > "$out/resources-postgres.md" || status=1
else
	note "- resources (Postgres): SKIPPED: no Postgres at localhost or MEASURE_POSTGRES_URL, which counts the idle SQL statements"
fi

echo
echo "Summary: $summary"
exit "$status"
