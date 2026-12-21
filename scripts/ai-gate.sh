#!/bin/sh
# The owner's part of the AI release gate (#625), in one command: make ai-gate.
#
# 1. The answer-quality eval on a hosted model: the one that CONTINUA_AI_PROVIDER
#    and CONTINUA_AI_MODEL name, of any hosted provider. azure and bedrock need
#    CONTINUA_AI_BASE_URL too. It must pass both marks: 80 % correct, and no unverified
#    citation shown as evidence. The server reads the key from the environment (such as
#    ANTHROPIC_API_KEY) or from the OS keychain, as it always does. This script never reads
#    or prints it. CONTINUA_AI_PROVIDER=chatgpt needs no key: it uses the ChatGPT sign-in of
#    the owner's own Continua. A plan that reaches its usage limit stops the eval.
# 2. Optional: the eval on a local Ollama model, only with AI_GATE_OLLAMA_MODEL set, such as
#    qwen3:8b. It must show no unverified citation as evidence, and each run must end with an
#    answer; its score is a record, with no mark.
# 3. The eval through Claude Code over MCP, signed in as it is. Its numbers are a record.
# 4. The resource check on SQLite, and on Postgres when one runs (MEASURE_POSTGRES_URL).
#
# Each step writes its report under bin/ai-gate/<time>/, and summary.md lists the
# verdicts, and each step that did not run. The exit status is 0 only when every step that is
# not optional ran, and every step that ran passed. Ctrl-C stops the whole gate.
# scripts/aieval/README.md says what each result means.
set -u
trap 'exit 130' INT TERM

cd "$(dirname "$0")/.." || exit 1
out="bin/ai-gate/$(date +%Y%m%d-%H%M%S)"
mkdir -p "$out"
summary="$out/summary.md"
status=0

note() {
	echo "$1" | tee -a "$summary"
}

# step runs a command. A command that a signal stopped (status 130 or more) stops the
# gate; another failure fails it at the end.
step() {
	"$@"
	rc=$?
	if [ "$rc" -ge 128 ]; then
		note "- stopped by a signal"
		exit "$rc"
	fi
	[ "$rc" -eq 0 ] || status=1
	return "$rc"
}

# verdict adds the verdict line of a report to the summary.
verdict() {
	if [ -f "$2/report.md" ]; then
		note "- $1: $(sed -n 3p "$2/report.md")"
	else
		note "- $1: FAIL: no report, see the output above"
	fi
}

# resources runs the resource check of one store and adds its verdict to the summary.
resources() {
	if step env MEASURE_AI=1 MEASURE_STORE="$1" "$out/measure" > "$out/resources-$1.md"; then
		note "- resources ($1): PASS: $out/resources-$1.md"
	else
		note "- resources ($1): FAIL: $out/resources-$1.md"
	fi
}

echo "# AI release gate, commit $(git rev-parse --short HEAD)" > "$summary"
echo >> "$summary"

# Plain binaries, not go run, which turns the status 130 of a stopped command into 1.
if ! go build -o "$out/continua" ./cmd/continua || ! go build -o "$out/aieval" ./scripts/aieval ||
	! go build -o "$out/measure" ./scripts/measure; then
	note "- build: FAIL"
	exit 1
fi

provider="${CONTINUA_AI_PROVIDER:-}"
case "$provider" in
anthropic | openai | gemini | mistral | xai | deepseek | groq | together | fireworks | cerebras | \
	moonshot | openrouter | vercel | huggingface | azure | bedrock | chatgpt)
	if [ -n "${CONTINUA_AI_MODEL:-}" ]; then
		step "$out/aieval" -bin "$out/continua" -label hosted -out "$out/hosted"
		verdict "hosted model ($provider, $CONTINUA_AI_MODEL)" "$out/hosted"
	else
		note "- hosted model: SKIPPED: set CONTINUA_AI_MODEL"
		status=1
	fi
	;;
*)
	note "- hosted model: SKIPPED: set CONTINUA_AI_PROVIDER to a hosted provider, such as anthropic or chatgpt, and CONTINUA_AI_MODEL (scripts/aieval/README.md lists them)"
	status=1
	;;
esac

ollama_model="${AI_GATE_OLLAMA_MODEL:-}"
if [ -z "$ollama_model" ]; then
	note "- Ollama (optional): NOT RUN: AI_GATE_OLLAMA_MODEL is not set, so this gate says nothing about the answers of local models"
elif curl -fsS -o "$out/ollama-tags.json" http://localhost:11434/api/tags; then
	step env CONTINUA_AI_PROVIDER=ollama CONTINUA_AI_BASE_URL= CONTINUA_AI_MODEL="$ollama_model" \
		CONTINUA_AI_FAST_MODEL= CONTINUA_AI_API_KEY= \
		"$out/aieval" -bin "$out/continua" -require citations -label ollama -out "$out/ollama"
	verdict "Ollama ($ollama_model)" "$out/ollama"
else
	note "- Ollama: SKIPPED: no Ollama server at localhost:11434 (ollama serve; ollama pull $ollama_model)"
	status=1
fi

if command -v claude > "$out/claude-path.txt"; then
	step "$out/aieval" -bin "$out/continua" -client claude-code -require none -label claude-code -out "$out/claude-code"
	verdict "Claude Code over MCP" "$out/claude-code"
else
	note "- Claude Code over MCP: SKIPPED: no claude command"
	status=1
fi

resources sqlite
if [ -n "${MEASURE_POSTGRES_URL:-}" ] || pg_isready -q -h localhost 2>&1; then
	resources postgres
else
	note "- resources (postgres): SKIPPED: no Postgres at localhost or MEASURE_POSTGRES_URL, which counts the idle SQL statements"
fi

echo
echo "Summary: $summary"
exit "$status"
