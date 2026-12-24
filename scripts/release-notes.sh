#!/usr/bin/env bash
# Writes a release's notes from its annotated tag's message.
# Usage: scripts/release-notes.sh TAG OUTFILE   (run inside the repository)
# Used by .github/workflows/release.yml; tested by test/release/release_notes_test.go.
#
# Fails, so the release stops before anything is published, when TAG is not an
# annotated tag or its message has no text:
#  - for a lightweight tag, git's %(contents) is the tagged commit's message,
#    which would silently become the release notes;
#  - an annotated tag with an empty message still yields one newline, so a plain
#    "file is non-empty" test passes and the release gets a blank body;
#  - a signed tag's %(contents) ends with its armored signature, which would
#    count as text and land in the notes, so it is cut off. Using the subject
#    and body fields instead would join the first paragraph's lines and drop the
#    blank line after it, which breaks Markdown lists.
# This is the same script helium-hellbender uses.
set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "usage: $0 TAG OUTFILE" >&2
  exit 2
fi
tag=$1
out=$2

if [[ "$(git cat-file -t "refs/tags/${tag}" 2>/dev/null || true)" != tag ]]; then
  echo "::error::tag ${tag} is not annotated; create it with git tag -a" >&2
  exit 1
fi

contents=$(git tag -l --format='%(contents)' "${tag}")
signature=$(git tag -l --format='%(contents:signature)' "${tag}")
printf '%s\n' "${contents%"${signature}"}" >"${out}"
cat "${out}"

if ! grep -q '[^[:space:]]' "${out}"; then
  echo "::error::tag ${tag} has no message; the release would have no notes" >&2
  exit 1
fi
