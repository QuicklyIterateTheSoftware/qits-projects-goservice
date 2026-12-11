#!/usr/bin/env bash
# One-shot read-through walker for qits-3397 (owner ruling 2026-12-09).
# Lists every project, idea, work item (<4000) and open pitch from the retiring
# Java qits-projects-service and reads each once through qits-projects-goservice
# so read-through migrates them in dependency order with no DB copy.
#
# Usage:
#   JAVA_URL=https://projects-java.qits.wohlben.eu \
#   GO_URL=https://projects.qits.wohlben.eu \
#   QITS_TOKEN=<token> \
#   ./scripts/migrate-readthrough.sh
set -euo pipefail

: "${JAVA_URL:?set JAVA_URL (retiring Java qits-projects-service origin)}"
: "${GO_URL:?set GO_URL (qits-projects-goservice origin)}"
: "${QITS_TOKEN:?set QITS_TOKEN (bearer token with qits:admin or qits:system)}"

auth=(-H "Authorization: Bearer $QITS_TOKEN" -H "Accept: application/json")

echo "=== 1/4 Projects ==="
projects=$(curl -fsS "${auth[@]}" "$JAVA_URL/projects/api/projects")
project_ids=$(printf '%s' "$projects" | jq -r '.entries[].project.id')
for pid in $project_ids; do
  curl -fsS -o /dev/null "${auth[@]}" "$GO_URL/projects/api/projects/$pid"
  echo "  project $pid"
done

echo "=== 2/4 Ideas ==="
for pid in $project_ids; do
  ideas=$(curl -fsS "${auth[@]}" "$JAVA_URL/projects/api/ideas?project=$pid&archived=true" || echo '{"ideas":[]}')
  for iid in $(printf '%s' "$ideas" | jq -r '.ideas[].id'); do
    curl -fsS -o /dev/null "${auth[@]}" "$GO_URL/projects/api/ideas/$iid" || true
  done
  echo "  ideas for project $pid done"
done

echo "=== 3/4 Work items (comments + non-VERIFIED dossiers migrated automatically) ==="
total=0
for pid in $project_ids; do
  work=$(curl -fsS "${auth[@]}" "$JAVA_URL/projects/api/projects/$pid/work")
  ids=$(printf '%s' "$work" | jq -r '.entities[] | (.qualifiedId // .id)')
  for wid in $ids; do
    curl -fsS -o /dev/null "${auth[@]}" "$GO_URL/projects/api/work/$wid" || echo "  WARN: failed $wid" >&2
    total=$((total + 1))
    if [ $((total % 250)) -eq 0 ]; then
      echo "  migrated $total work items..."
    fi
  done
done
echo "  total work items walked: $total"

echo "=== 4/4 Open pitches ==="
for pid in $project_ids; do
  pitches=$(curl -fsS "${auth[@]}" "$JAVA_URL/projects/api/pitches?project=$pid" || echo '{"pitches":[]}')
  for pitch_id in $(printf '%s' "$pitches" | jq -r '.pitches[].id'); do
    curl -fsS -o /dev/null "${auth[@]}" "$GO_URL/projects/api/pitches/$pitch_id" || true
  done
  echo "  pitches for project $pid done"
done

echo "Done. Unset QITS_PROJECTS_JAVA_URL on qits-projects-goservice once verified."
