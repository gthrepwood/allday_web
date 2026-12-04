#!/bin/sh
set -eu

if [ "$#" -ne 0 ]; then
	printf 'Usage: %s\n' "$0" >&2
	exit 2
fi

if ! command -v docker >/dev/null 2>&1; then
	printf 'docker command not found\n' >&2
	exit 127
fi

repo_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$repo_dir"

version=$(cat VERSION)
case "$version" in
	*.*.*) ;;
	*)
		printf 'VERSION must contain major.minor.patch, got: %s\n' "$version" >&2
		exit 2
		;;
esac

major=${version%%.*}
remaining=${version#*.}
minor=${remaining%%.*}
patch=${remaining#*.}
for component in "$major" "$minor" "$patch"; do
	case "$component" in
		''|*[!0-9]*)
			printf 'VERSION must contain numeric major.minor.patch, got: %s\n' "$version" >&2
			exit 2
			;;
	esac
done
case "$patch" in
	*.*)
		printf 'VERSION must contain major.minor.patch, got: %s\n' "$version" >&2
		exit 2
		;;
esac

next_version="$major.$minor.$(expr "$patch" + 1)"
repository="docker.io/gthrepwood/allday_web"
versioned_image="$repository:v$next_version"
latest_image="$repository:latest"

commit=$(git rev-parse --short HEAD 2>/dev/null || echo "unknown")
build_date=$(date -u +"%Y-%m-%dT%H:%M:%SZ")

docker build --file Dockerfile \
	--build-arg "VERSION=$version" \
	--build-arg "COMMIT=$commit" \
	--build-arg "BUILD_DATE=$build_date" \
	--tag "$versioned_image" .
docker push "$versioned_image"
docker tag "$versioned_image" "$latest_image"
docker push "$latest_image"
printf '%s\n' "$next_version" > VERSION
