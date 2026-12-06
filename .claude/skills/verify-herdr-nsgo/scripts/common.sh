# Shared paths for the verify-herdr-nsgo scripts. Source it; do not run it.
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)"
APP_ID="dev.herdr.nsgo.verify"          # never the real dev.herdr.nsgo: its hosts, keys and prefs stay untouched
APP_NAME="herdr-nsgo-verify"
PORT="${VERIFY_PORT:-18765}"
STATE="${TMPDIR:-/tmp}"; STATE="${STATE%/}/verify-herdr-nsgo"  # dev log, pid, NSGo overlay; removed by cleanup
EVIDENCE_ROOT="$ROOT/.nsgo/verify"         # proof; gitignored, kept by cleanup
SESSION="$ROOT/.nsgo/automation.yaml"
mkdir -p "$STATE"
