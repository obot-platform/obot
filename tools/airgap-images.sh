#!/usr/bin/env bash
# Moves the images an Obot release pulls into a private registry that no machine can reach together with the internet.
#
#   airgap-images.sh save <images.txt> <archive.tar>   On a machine with internet access, pull every image in a
#                                                       release's images.txt into one archive.
#   airgap-images.sh load <archive.tar> <registry>      Inside the air gap, push every image in the archive to registry,
#                                                       such as registry.example.com/mirror.
#
# Both need crane (https://github.com/google/go-containerregistry/tree/main/cmd/crane), and load needs crane to be
# logged in to registry. load extracts the archive under TMPDIR first. Images keep their digests and every platform
# they're built for.
set -euo pipefail

# Remove the working directory of save or load however the script exits.
work=""
trap '[ -z "$work" ] || rm -rf "$work"' EXIT

usage() {
	sed -n '4,7s/^# \{0,1\}//p' "$0" >&2
	exit 2
}

# save pulls each image in list into its own OCI layout, images/<n> for the nth image, and archives the layouts with a
# copy of list for load to read. The layouts share one blobs directory, so layers that images have in common are stored
# once. It works next to archive rather than under TMPDIR, since the archive's filesystem has room for the images.
save() {
	local list=$1 archive=$2 image n=0
	work=$(mktemp -d "$archive.XXXXXX")
	mkdir "$work/blobs" "$work/images"

	cp "$list" "$work/images.txt"
	while read -r image <&3; do
		[ -n "$image" ] || continue
		n=$((n + 1))
		mkdir "$work/images/$n"
		# Point the layout's blobs at the shared directory. crane skips blobs that are already there.
		ln -s ../../blobs "$work/images/$n/blobs"
		# An OCI layout keeps a multi-platform image's whole index, and every manifest as it was published.
		echo "Saving $image"
		crane pull --format=oci "$image" "$work/images/$n"
	done 3<"$work/images.txt"

	tar -cf "$archive" -C "$work" images.txt blobs images
	echo "Saved $n images to $archive"
}

# load pushes each image in archive to registry, numbering the images the way save did. The archive may be on
# read-only media, so it's extracted under TMPDIR.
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

# mirror_ref prints where load pushes image in registry: under its path without its registry's host, which is where
# OBOT_SERVER_IMAGE_REGISTRY expects Obot's images and where a runtime mirror looks for the rest.
mirror_ref() {
	local image=$1 registry=$2 host="" path=$1 name
	# The first component is a registry host only when it looks like one; otherwise the image is on Docker Hub.
	case $image in
	*/*)
		host=${image%%/*}
		case $host in
		*.* | *:* | localhost) path=${image#*/} ;;
		*) host="" ;;
		esac
		;;
	esac
	# Docker Hub keeps its official images, such as postgres, under library/.
	case $host in
	"" | docker.io | index.docker.io)
		case $path in
		*/*) ;;
		*) path=library/$path ;;
		esac
		;;
	esac

	# Push an image listed with a tag and a digest by its tag, so the registry doesn't treat it as untagged. The digest
	# doesn't change, since the manifest is pushed as it was saved. An image listed by digest alone is pushed by digest.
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
