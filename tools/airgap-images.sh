#!/usr/bin/env bash
# Moves the images an Obot release pulls into an air-gapped registry.
#
#   airgap-images.sh save <images.txt> <archive.tar>   On a machine with internet access, pull every image in a
#                                                       release's images.txt into one archive.
#   airgap-images.sh load <archive.tar> <registry>      Inside the air gap, push every image in the archive to registry,
#                                                       such as registry.example.com/mirror.
#
# Both need crane, logged in to registry for load. Images keep their digests and platforms.
set -euo pipefail

work=""
trap '[ -z "$work" ] || rm -rf "$work"' EXIT

usage() {
	sed -n '4,7s/^# \{0,1\}//p' "$0" >&2
	exit 2
}

# save works next to archive rather than under TMPDIR, since the archive's filesystem has room for the images.
save() {
	local list=$1 archive=$2 image n=0
	work=$(mktemp -d "$archive.XXXXXX")
	mkdir "$work/blobs" "$work/images"

	cp "$list" "$work/images.txt"
	while read -r image <&3; do
		[ -n "$image" ] || continue
		n=$((n + 1))
		mkdir "$work/images/$n"
		# Share one blobs directory so common layers are stored once.
		ln -s ../../blobs "$work/images/$n/blobs"
		echo "Saving $image"
		crane pull --format=oci "$image" "$work/images/$n"
	done 3<"$work/images.txt"

	tar -cf "$archive" -C "$work" images.txt blobs images
	echo "Saved $n images to $archive"
}

load() {
	local archive=$1 registry=${2%/} image dest n=0
	work=$(mktemp -d)
	tar -xf "$archive" -C "$work"

	while read -r image <&3; do
		[ -n "$image" ] || continue
		n=$((n + 1))
		dest=$(mirror_ref "$image" "$registry")
		echo "Pushing $image to $dest"
		crane push "$work/images/$n" "$dest"
	done 3<"$work/images.txt"
	echo "Pushed $n images to $registry"
}

# mirror_ref drops the image's registry host, which is where OBOT_SERVER_IMAGE_REGISTRY expects Obot's images.
mirror_ref() {
	local image=$1 registry=$2 host="" path=$1 name
	case $image in
	*/*)
		host=${image%%/*}
		case $host in
		*.* | *:* | localhost) path=${image#*/} ;;
		*) host="" ;;
		esac
		;;
	esac
	case $host in
	"" | docker.io | index.docker.io)
		case $path in
		*/*) ;;
		*) path=library/$path ;;
		esac
		;;
	esac

	# Push tag@digest by its tag so it isn't untagged; the digest is unchanged.
	case $path in
	*@*)
		name=${path%@*}
		case ${name##*/} in
		*:*) path=$name ;;
		esac
		;;
	esac
	echo "$registry/$path"
}

command -v crane >/dev/null || {
	echo "airgap-images.sh needs crane: https://github.com/google/go-containerregistry/tree/main/cmd/crane" >&2
	exit 1
}

case ${1:-} in
save) [ $# -eq 3 ] || usage; save "$2" "$3" ;;
load) [ $# -eq 3 ] || usage; load "$2" "$3" ;;
*) usage ;;
esac
