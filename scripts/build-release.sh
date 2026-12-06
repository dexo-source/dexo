#!/usr/bin/env bash
set -euo pipefail

if [[ $# -gt 1 || ${1:-} == "--help" || ${1:-} == "-h" ]]; then
  echo "用法：bash scripts/build-release.sh [版本号]"
  echo "示例：bash scripts/build-release.sh v0.1.0（默认版本号：dev）"
  exit 0
fi

version=${1:-dev}
if [[ ! $version =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]]; then
  echo "版本号只能包含字母、数字、点、下划线和连字符，且须以字母或数字开头。" >&2
  exit 1
fi

for tool in go tar zip mktemp; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "缺少构建工具：$tool" >&2
    exit 1
  fi
done
if command -v shasum >/dev/null 2>&1; then
  checksum=(shasum -a 256)
elif command -v sha256sum >/dev/null 2>&1; then
  checksum=(sha256sum)
else
  echo "缺少校验工具：请安装 shasum 或 sha256sum。" >&2
  exit 1
fi

project_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
output_dir="$project_dir/dist/$version"
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/dexo-release.XXXXXX")
trap 'rm -rf -- "$work_dir"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

cd "$project_dir"
mkdir -p "$work_dir/archives"
for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
  target_os=${target%/*}
  target_arch=${target#*/}
  name="dexo_${version}_${target_os}_${target_arch}"
  package_dir="$work_dir/$name"
  binary=dexo
  if [[ $target_os == windows ]]; then
    binary=dexo.exe
  fi

  echo "正在构建 ${target}…"
  mkdir -p "$package_dir"
  CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" \
    go build -mod=readonly -trimpath -ldflags="-s -w -X dexo/internal/client/cli.version=$version" -o "$package_dir/$binary" ./cmd/dexo
  cp README.md "$package_dir/README.md"
  if [[ $target_os == windows ]]; then
    (cd "$package_dir" && zip -q "$work_dir/archives/$name.zip" "$binary" README.md)
  else
    COPYFILE_DISABLE=1 tar -czf "$work_dir/archives/$name.tar.gz" -C "$package_dir" "$binary" README.md
  fi
done

(
  cd "$work_dir/archives"
  "${checksum[@]}" ./*.tar.gz ./*.zip > checksums.txt
)
# 所有目标构建成功后再输出，失败时保留之前的发布包。
mkdir -p "$output_dir"
for artifact in "$work_dir/archives/"*; do
  mv -f "$artifact" "$output_dir/"
done
echo "构建完成：$output_dir"
