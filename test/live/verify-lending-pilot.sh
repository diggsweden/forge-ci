#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
# SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

# Offline replay of the retained joined Linux pilot evidence. The operator
# must collect it directly from the two forges and the disposable worker.
set -euo pipefail
if [[ $# != 6 ]]; then
  echo 'usage: bash test/live/verify-lending-pilot.sh DIR SHA GH_RUN GH_WORKER FORGEJO_RUN FORGEJO_RUNNER' >&2
  exit 2
fi
dir=$1 sha=$2 run=$3 worker=$4 forge_run=$5 runner=$6
jq -e --arg sha "$sha" --argjson run "$run" '
  length == 1 and (.[0] | .id == $run and .head_sha == $sha and .run_attempt == 1
    and .event == "workflow_dispatch" and .status == "completed" and .conclusion == "success")
' "$dir/gh-run.json" >/dev/null
jq -e --argjson worker "$worker" --argjson run "$run" '
  .jobs | length == 2
    and all(.[]; .run_id == $run and .run_attempt == 1)
    and any(.[]; .name == "Verify approved runner availability" and .conclusion == "success")
    and any(.[]; .name == "Lend one linux/amd64 runner" and .runner_id == $worker and .conclusion == "success"
      and ([.steps[] | select(.conclusion == "success") | .name] |
        index("Check Forgejo reachability without a registration token") != null and
        index("Fetch the lending script") != null and index("Lend this VM for one job") != null))
' "$dir/gh-jobs.json" >/dev/null
label=$(jq -er --argjson run "$forge_run" '
  select(length == 1) | .[0] | select(.run_id == $run and .status == "success" and .task_id > 0)
    | .runs_on | select(length == 1) | .[0] | strings | select(length > 0)
' "$dir/forgejo-jobs.json")
jq -e -s --arg label "$label" --argjson run "$forge_run" --slurpfile authorized "$dir/forgejo-jobs.json" '
  length == 2 and all(.[]; length == 1 and (.[0] | .status == "waiting" and .task_id == 0 and .runs_on == [$label]))
    and ($authorized[0][0].repo_id | type == "number" and . > 0)
    and (.[0][0].repo_id | type == "number" and . > 0)
    and .[0][0].repo_id != $authorized[0][0].repo_id and .[0][0].run_id != $run
    and .[0][0].repo_id == .[1][0].repo_id
    and .[0][0].id == .[1][0].id and .[0][0].run_id == .[1][0].run_id
' "$dir/unrelated-before.json" "$dir/unrelated-after.json" >/dev/null
jq -e --argjson runner "$runner" '.id == $runner and .ephemeral == true' "$dir/forgejo-runner.json" >/dev/null
jq -e 'if type == "array" then . == [] else .total_count == 0 and .runners == [] end' "$dir/forgejo-runners-after.json" >/dev/null
jq -e '. == true' "$dir/gh-cleanup.json" >/dev/null
jq -e --argjson run "$forge_run" 'length == 1 and (.[0] | .run_id == $run and .name == "lending-result" and .id > 0 and .size_in_bytes > 0 and .expired == false)' "$dir/artifacts.json" >/dev/null
python3 - "$dir/artifact.zip" <<'PY'
import sys
from zipfile import ZipFile

expected = b'lending-one-job\n'
with ZipFile(sys.argv[1]) as archive:
    members = archive.infolist()
    if len(members) != 1 or members[0].filename != 'result.txt' or members[0].file_size != len(expected):
        raise SystemExit('unexpected lending artifact entries')
    if archive.read(members[0]) != expected:
        raise SystemExit('lending artifact bytes do not match')
PY
printf 'Joined Linux lending evidence matched: GitHub run %s, Forgejo run %s\n' "$run" "$forge_run"
