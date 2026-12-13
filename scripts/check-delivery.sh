#!/usr/bin/env bash
# Run this on a development machine with a local hc core. The model endpoints
# are loopback HTTP fixtures. Never run the paid native-image suite here.
set -euo pipefail
cd "$(dirname "$0")/.."
for binary in go hc pi codex claude python3; do
  if ! command -v "$binary" >/dev/null; then
    printf '缺少 %s，无法完成真实编辑器回归。\n' "$binary" >&2
    exit 1
  fi
done
hc --version
pi --version
codex --version
claude --version
export HERDR_TEST_PI_DELIVERY=1 HERDR_TEST_CODEX_DELIVERY=1 HERDR_TEST_CLAUDE_DELIVERY=1
export HERDR_TEST_IMAGE=1 HERDR_TEST_GESTURE=1
suite='^Test(LivePiBusyDelivery|LivePiFollowUpGesture|LiveCodexDelivery|LiveClaudeDelivery|LiveChatImageDelivery|ChatRefreshReadsOverTheSwappedLink|Delivery.*|SubmitChatImage.*|ImageReceipt.*|PermissionTargetChanged|InlineApprovalOnlyOnce)$'
log=$(mktemp)
trap 'rm -f "$log"' EXIT
go test -race -count=1 -v -timeout 4m -run "$suite" . | tee "$log"
for test in LivePiBusyDelivery LivePiFollowUpGesture LiveCodexDelivery LiveClaudeDelivery LiveChatImageDelivery ChatRefreshReadsOverTheSwappedLink DeliveryMergedPiUI; do
  if ! grep -q "^--- PASS: Test${test} " "$log"; then
    printf '未验证 Test%s，请检查测试名称和运行环境。\n' "$test" >&2
    exit 1
  fi
done
