#!/usr/bin/env bash
# A complete pinned production tree plus byte-identical candidate oracles.
# No candidate production code or unrelated candidate fixtures enter this RED.
set -euo pipefail
baseline=$(git rev-parse "${3:-321f11c1a4d23302961c223ac030fd09e3f9e6e8}^{commit}")
candidate=$(git rev-parse "$1^{commit}")
tree="$2"
test ! -e "$tree"
git worktree add --detach "$tree" "$baseline"
printf 'baseline=%s tree=%s candidate=%s\n' "$baseline" "$(git rev-parse "$baseline^{tree}")" "$candidate"
for target in \
  backend/internal/handler/openai_409_http_rebuild_test.go \
  backend/internal/handler/openai_409_ws_rebuild_test.go \
  backend/internal/handler/openai_409_ws_oracle_test.go \
  backend/internal/handler/openai_lossy_protocol_test.go \
  backend/internal/service/openai_lossy_protocol_test.go; do
  git show "$candidate:$target" > "$tree/$target"
  expected=$(git rev-parse "$candidate:$target")
  actual=$(git hash-object "$tree/$target")
  test "$expected" = "$actual"
  printf 'oracle=%s candidate_blob=%s actual=%s\n' "$target" "$expected" "$actual"
done
# Pinned baselines predate the bounded replay-collector parameter that upstream
# later added to proxyOpenAIWSHTTPBridgeTurn. Their production tree has no such
# parameter, so a byte-identical candidate oracle would fail to compile and could
# not produce behavioral RED evidence. Adapt only that argument in the copied
# candidate test, and record it; production below must still match the baseline.
shim_test="$tree/backend/internal/service/openai_lossy_protocol_test.go"
if ! grep -q 'replayCollector \*openAIWSToolCallReplayCollector' "$tree/backend/internal/service/openai_ws_http_bridge.go"; then
  python3 - "$shim_test" <<'PY'
import sys
from pathlib import Path

path = Path(sys.argv[1])
source = path.read_text()
marker = '"gpt-5.1", "", "", "", "", 1, nil,\n'
adapted = '"gpt-5.1", "", "", "", "", 1,\n'
if source.count(marker) != 1:
    raise SystemExit(f'expected exactly one legacy bridge call, found {source.count(marker)}')
path.write_text(source.replace(marker, adapted))
print(f'compat=bridge-replay-collector-dropped baseline_signature=legacy file={path.name}')
PY
  printf 'compat_sha256=%s\n' "$(sha256sum "$shim_test" | cut -d' ' -f1)"
else
  printf 'compat=none baseline_signature=current\n'
fi
# Includes every production path and dependency, not just the defect files.
git -C "$tree" diff --exit-code "$baseline" -- . ':!**/*_test.go'
for target in backend/internal/service/openai_lossy_history_restart.go backend/internal/service/openai_agent_recovery_diagnostics.go backend/internal/service/openai_agent_message_recovery.go backend/internal/service/openai_responses_namespace.go; do
  expected=$(git rev-parse "$baseline:$target")
  actual=$(git hash-object "$tree/$target")
  test "$expected" = "$actual"
  printf 'production=%s baseline_blob=%s actual=%s\n' "$target" "$expected" "$actual"
done
