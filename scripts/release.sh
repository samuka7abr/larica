#!/bin/sh
# Writes into the values that GitOps reads the SHA of a commit whose images were
# published, and pushes that to main. Run by CI: it leaves the clone detached.
#
# Usage: release.sh <sha>
set -eu

sha=$1
file=deploy/environments/image.yaml

# The commit goes out in the name of the author of the repository.
export GIT_AUTHOR_NAME="Samuel Abrão"
export GIT_AUTHOR_EMAIL="163413922+samuka7abr@users.noreply.github.com"
export GIT_COMMITTER_NAME="$GIT_AUTHOR_NAME"
export GIT_COMMITTER_EMAIL="$GIT_AUTHOR_EMAIL"

for attempt in 1 2 3 4 5; do
	git fetch --quiet origin main
	git checkout --quiet --detach FETCH_HEAD
	current=$(sed -n 's/^ *tag: *\([0-9a-f]\{40\}\)$/\1/p' "$file")
	# Runs on main finish in any order. A late one must not bring back an
	# older version.
	if [ -n "$current" ] && git merge-base --is-ancestor "$sha" "$current"; then
		echo "main already runs $current, which includes $sha"
		exit 0
	fi
	cat >"$file" <<VALUES
# The version that runs in the clusters. CI writes it after publishing the
# images of a commit on main: scripts/release.sh. Do not edit by hand.
common:
  image:
    tag: $sha
VALUES
	git commit --quiet --message "chore(deploy): run $(printf %.12s "$sha")" -- "$file"
	! git push --quiet origin HEAD:main || exit 0
	sleep "$attempt"
done
echo "could not push to main" >&2
exit 1
